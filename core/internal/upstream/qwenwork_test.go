package upstream

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"buddy-gateway/internal/config"
)

func TestQwenAESRoundTripShape(t *testing.T) {
	key := "0123456789abcdef" // 16 bytes, key == iv
	out, err := qwenAESEncrypt(`{"uid":"u1"}`, key)
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	raw, err := base64.StdEncoding.DecodeString(out)
	if err != nil {
		t.Fatalf("base64: %v", err)
	}
	if len(raw)%aes.BlockSize != 0 {
		t.Fatalf("ciphertext not block aligned: %d", len(raw))
	}
	// Decrypt with key==iv using CBC to prove the scheme matches the reference.
	block, err := aes.NewCipher([]byte(key))
	if err != nil {
		t.Fatalf("cipher: %v", err)
	}
	plain := make([]byte, len(raw))
	dec := cipher.NewCBCDecrypter(block, []byte(key)[:aes.BlockSize])
	dec.CryptBlocks(plain, raw)
	pad := int(plain[len(plain)-1])
	if pad <= 0 || pad > aes.BlockSize {
		t.Fatalf("bad pkcs7 pad: %d", pad)
	}
	got := string(plain[:len(plain)-pad])
	if got != `{"uid":"u1"}` {
		t.Fatalf("round trip mismatch: %q", got)
	}
}

func TestQwenAuthHeadersSignature(t *testing.T) {
	m := &qwenSignMaterial{cosyKey: "KEY", info: "INFO", uid: "uid-1"}
	body := `{"a":1}`
	headers := qwenAuthHeaders(m, body, "/algo/api/v2/service/pro/sse/agent_chat_generation", 1700000000, "req-1")

	auth := headers["Authorization"]
	if !strings.HasPrefix(auth, "Bearer COSY.") {
		t.Fatalf("unexpected authorization prefix: %q", auth)
	}
	parts := strings.Split(strings.TrimPrefix(auth, "Bearer COSY."), ".")
	if len(parts) != 2 {
		t.Fatalf("expected 2 parts, got %d", len(parts))
	}

	// The header blob must decode back to the documented shape.
	raw, err := base64.StdEncoding.DecodeString(parts[0])
	if err != nil {
		t.Fatalf("decode header blob: %v", err)
	}
	var hdr map[string]any
	if err := json.Unmarshal(raw, &hdr); err != nil {
		t.Fatalf("header blob is not JSON: %v", err)
	}
	if hdr["version"] != "v1" || hdr["info"] != "INFO" || hdr["requestId"] != "req-1" {
		t.Fatalf("unexpected header blob: %v", hdr)
	}

	// Recompute the signature the way the upstream does.
	expected := md5.Sum([]byte(parts[0] + "\n" + "KEY" + "\n" + "1700000000" + "\n" + body + "\n" +
		"/api/v2/service/pro/sse/agent_chat_generation"))
	if parts[1] != hex.EncodeToString(expected[:]) {
		t.Fatalf("signature mismatch: got %s want %s", parts[1], hex.EncodeToString(expected[:]))
	}

	// The /algo prefix must be stripped from the signed path.
	if headers["Cosy-Date"] != "1700000000" || headers["Cosy-User"] != "uid-1" || headers["Cosy-Key"] != "KEY" {
		t.Fatalf("missing cosy headers: %v", headers)
	}
}

func TestQwenAuthHeadersStripsQueryAndAlgo(t *testing.T) {
	m := &qwenSignMaterial{cosyKey: "K", info: "I", uid: "u"}
	a := qwenAuthHeaders(m, "b", "/algo/api/v2/x?FetchKeys=1", 1, "r")
	b := qwenAuthHeaders(m, "b", "/api/v2/x", 1, "r")
	if a["Authorization"] != b["Authorization"] {
		t.Fatalf("query string must not affect the signature")
	}
}

func TestQwenEnvelopeUnwrapsNestedBody(t *testing.T) {
	inner := `{"choices":[{"delta":{"content":"hi"}}],"id":"c1"}`
	outer := `{"headers":{"X-Model-Name":["pool"]},"body":` + mustJSONString(inner) + `,"statusCodeValue":200}`

	chunk, ok := qwenEnvelope(outer)
	if !ok {
		t.Fatalf("expected a chunk")
	}
	if chunk["id"] != "c1" {
		t.Fatalf("unexpected chunk: %v", chunk)
	}
}

func TestQwenEnvelopeSkipsEmptyAndDone(t *testing.T) {
	for _, raw := range []string{"", "[DONE]", `{}`, `{"body":""}`, `{"body":"[DONE]"}`, `not json`} {
		if _, ok := qwenEnvelope(raw); ok {
			t.Fatalf("expected %q to be skipped", raw)
		}
	}
}

func TestQwenBuildBodyClampsAndCarriesBusiness(t *testing.T) {
	req := ChatRequest{
		Model:     "qwen4-max",
		Messages:  []map[string]any{{"role": "user", "content": "hi"}},
		MaxTokens: 999999,
	}
	body, err := qwenBuildBody(req, "qwen4-max", "rid", "sid", true)
	if err != nil {
		t.Fatalf("build body: %v", err)
	}
	params := body["parameters"].(map[string]any)
	if params["max_tokens"] != qwenMaxTokens {
		t.Fatalf("max_tokens not clamped: %v", params["max_tokens"])
	}
	biz, ok := body["business"].(map[string]any)
	if !ok || biz["product"] != "qoder_work" {
		t.Fatalf("business.product is mandatory, got %v", body["business"])
	}
	mc := body["model_config"].(map[string]any)
	if mc["key"] != "qwen4-max" || mc["is_reasoning"] != true {
		t.Fatalf("model_config mismatch: %v", mc)
	}
}

func TestQwenBuildBodyRejectsEmptyMessages(t *testing.T) {
	if _, err := qwenBuildBody(ChatRequest{Model: "flash"}, "flash", "r", "s", false); err == nil {
		t.Fatal("expected an error for empty messages")
	}
}

func TestQwenTierCatalog(t *testing.T) {
	c := &Client{}
	models, src, err := c.FetchQwenModels(config.Account{Product: config.ProductQwenWork, BearerToken: "t"})
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if src != "qwenwork_tiers" {
		t.Fatalf("unexpected source %q", src)
	}
	if len(models) == 0 {
		t.Fatal("expected a non-empty tier catalog")
	}
	seen := map[string]bool{}
	for _, m := range models {
		if m.ID == "" || m.UpstreamID == "" {
			t.Fatalf("tier missing id: %+v", m)
		}
		if m.UpstreamID == "" {
			t.Fatalf("tier missing upstream key (X-Model-Key): %+v", m)
		}
		if seen[m.ID] {
			t.Fatalf("duplicate tier %q", m.ID)
		}
		seen[m.ID] = true
		if m.Product != config.ProductQwenWork || m.Site != config.SiteDomestic {
			t.Fatalf("tier has wrong product/site: %+v", m)
		}
	}
	if !seen["qwen4-max"] {
		t.Fatal("expected the flagship tier qwen4-max")
	}
}

func TestQwenChunkError(t *testing.T) {
	if got := qwenChunkError(map[string]any{"error": map[string]any{"message": "boom"}}); got != "boom" {
		t.Fatalf("got %q", got)
	}
	if got := qwenChunkError(map[string]any{"choices": []any{}}); got != "" {
		t.Fatalf("expected no error, got %q", got)
	}
}

func mustJSONString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func TestQwenResolveTierMapsAliases(t *testing.T) {
	cases := map[string]string{
		"qwenwork-ultimate":  "flagship",
		"qwenwork-advanced":  "pro",
		"qwenwork-standard":  "flash",
		"qwenwork-lite":      "lite",
		"qwen4-max-preview":  "qwen4-max",
		"deepseek-v4-flash":  "deepseek-flash",
		"qwen4-max":          "qwen4-max",
		"GLM-5.3":            "glm-5.3",
		"":                   "flash",
		"some-unknown-model": "some-unknown-model",
	}
	for in, want := range cases {
		if got := qwenResolveTier(in); got != want {
			t.Errorf("qwenResolveTier(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestQwenReadStreamToolCallsDeltaAndOrder(t *testing.T) {
	wrap := func(inner string) string {
		b, _ := json.Marshal(map[string]any{"body": inner})
		return "data: " + string(b) + "\n\n"
	}
	sse := strings.Join([]string{
		wrap(`{"id":"q1","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_a","function":{"name":"read","arguments":"{\"path\":"}}]}}]}`),
		wrap(`{"id":"q1","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"a.go\"}"}}]}}]}`),
		wrap(`{"id":"q1","choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"id":"call_b","function":{"name":"write","arguments":"{\"ok\":true}"}}]}}]}`),
		wrap(`{"id":"q1","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":12,"completion_tokens":8,"total_tokens":20}}`),
		"data: [DONE]\n\n",
	}, "")

	var events []StreamEvent
	c := &Client{}
	res, err := c.qwenReadStream(strings.NewReader(sse), "qwen4-max", time.Now(), func(ev StreamEvent) {
		events = append(events, ev)
	})
	if err != nil {
		t.Fatalf("qwenReadStream failed: %v", err)
	}
	if len(res.ToolCalls) != 2 {
		t.Fatalf("expected 2 tool calls, got %d", len(res.ToolCalls))
	}
	if res.ToolCalls[0].ID != "call_a" || res.ToolCalls[0].Name != "read" || res.ToolCalls[0].Arguments != `{"path":"a.go"}` {
		t.Fatalf("unexpected tool 0: %+v", res.ToolCalls[0])
	}
	if res.ToolCalls[1].ID != "call_b" || res.ToolCalls[1].Name != "write" || res.ToolCalls[1].Arguments != `{"ok":true}` {
		t.Fatalf("unexpected tool 1: %+v", res.ToolCalls[1])
	}

	var gotArgs strings.Builder
	var gotNames []string
	var sawFinish bool
	for _, ev := range events {
		if ev.Type == "tool_delta" && ev.ToolIndex == 0 {
			if ev.ToolName != "" {
				gotNames = append(gotNames, ev.ToolName)
			}
			gotArgs.WriteString(ev.ToolArgsDelta)
		}
		if ev.Type == "finish" {
			sawFinish = true
			if ev.FinishReason != "tool_calls" || ev.Usage == nil || ev.Usage.TotalTokens != 20 {
				t.Fatalf("unexpected finish event: %+v", ev)
			}
		}
	}
	if len(gotNames) != 1 || gotNames[0] != "read" {
		t.Fatalf("expected single tool name delta 'read', got %v", gotNames)
	}
	if gotArgs.String() != `{"path":"a.go"}` {
		t.Fatalf("expected incremental tool args without duplication, got %q", gotArgs.String())
	}
	if !sawFinish {
		t.Fatal("expected finish event")
	}
}
