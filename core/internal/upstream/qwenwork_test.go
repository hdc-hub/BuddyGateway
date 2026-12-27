package upstream

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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

func TestQwenDomesticStaticFallbackCatalog(t *testing.T) {
	// No reachable HTTP client -> live read fails -> static fallback must
	// mirror the real domestic catalog (16 tiers, 1M context except
	// minimax-m4 500K / kimi-k3.2-flash 999963), not the old 131K values.
	c := &Client{}
	models, src, err := c.FetchQwenModels(context.Background(), config.Account{Product: config.ProductQwenWork, BearerToken: "t"})
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if src != "qwenwork_tiers" {
		t.Fatalf("unexpected source %q", src)
	}
	if len(models) != 16 {
		t.Fatalf("expected 16 domestic tiers, got %d", len(models))
	}
	seen := map[string]config.ModelInfo{}
	for _, m := range models {
		if m.ID == "" || m.UpstreamID == "" {
			t.Fatalf("tier missing id/upstream: %+v", m)
		}
		if _, dup := seen[m.ID]; dup {
			t.Fatalf("duplicate tier %q", m.ID)
		}
		seen[m.ID] = m
		if m.Product != config.ProductQwenWork || m.Site != config.SiteDomestic {
			t.Fatalf("tier has wrong product/site: %+v", m)
		}
		if m.MaxInputTokens < 500000 {
			t.Fatalf("domestic tier %s context still too small: %d", m.ID, m.MaxInputTokens)
		}
		if !m.SupportsReasoning || !m.SupportsImages || !m.SupportsTools {
			t.Fatalf("domestic tier %s capability flags wrong: %+v", m.ID, m)
		}
	}
	for _, want := range []string{"flash", "pro", "qwen4-max", "qwen3.8-max-preview", "qwen3.8-flash", "kimi-k3.2-flash", "minimax-m4", "step-5", "glm-5.4", "ling-3.1-flash", "deepseek-flash", "deepseek-v4-pro", "glm-5.3", "glm-5.3-flash", "kimi-k3.1-pro", "minimax-m3.1-flash"} {
		if _, ok := seen[want]; !ok {
			t.Errorf("missing domestic tier %q", want)
		}
	}
	if seen["minimax-m4"].MaxInputTokens != 500000 {
		t.Errorf("minimax-m4 context = %d, want 500000", seen["minimax-m4"].MaxInputTokens)
	}
	if seen["kimi-k3.2-flash"].MaxInputTokens != 999963 {
		t.Errorf("kimi-k3.2-flash context = %d, want 999963", seen["kimi-k3.2-flash"].MaxInputTokens)
	}
	if seen["qwen4-max"].MaxInputTokens != 1000000 {
		t.Errorf("qwen4-max context = %d, want 1000000", seen["qwen4-max"].MaxInputTokens)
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
	// Legacy domestic aliases collapse to the tier keys the live upstream
	// actually exposes (flash / pro / qwen4-max / deepseek-flash ...).
	cases := map[string]string{
		"qwenwork-ultimate":  "pro",
		"qwenwork-advanced":  "pro",
		"qwenwork-standard":  "flash",
		"qwenwork-lite":      "flash",
		"qwen4-max-preview":  "qwen4-max",
		"deepseek-v4-flash":  "deepseek-flash",
		"qwen4-max":          "qwen4-max",
		"GLM-5.3":            "glm-5.3",
		"flash":              "flash",
		"pro":                "pro",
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

func TestQwenIntlStaticFallback(t *testing.T) {
	// No HTTP client -> live request fails -> static fallback must match the
	// real upstream catalog shape (three tiers, not marked free, context 1M/1M/900K).
	c := &Client{}
	models, src, err := c.FetchQwenModels(context.Background(), config.Account{Product: config.ProductQwenWorkIntl, BearerToken: "t", Site: config.SiteGlobal})
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if src != "qwenwork_intl_tiers" {
		t.Fatalf("unexpected source %q", src)
	}
	ids := map[string]bool{}
	ctx := map[string]int{}
	for _, m := range models {
		ids[m.ID] = true
		ctx[m.ID] = m.MaxInputTokens
		if m.Product != config.ProductQwenWorkIntl || m.Site != config.SiteGlobal {
			t.Fatalf("intl tier has wrong product/site: %+v", m)
		}
		if m.Free {
			t.Fatalf("intl tiers must not be marked free: %+v", m)
		}
		if m.SupportsReasoning {
			t.Fatalf("intl tiers report is_reasoning=false upstream: %+v", m)
		}
	}
	if len(ids) != 3 {
		t.Fatalf("expected exactly 3 international tiers, got %v", ids)
	}
	if ctx["qwork-auto"] != 1000000 || ctx["qwork-advanced"] != 1000000 || ctx["qwork-ultimate"] != 900000 {
		t.Fatalf("fallback context windows wrong: %v", ctx)
	}
	if ids["qwen4-max"] || ids["deepseek-v4-pro"] {
		t.Fatalf("domestic model ids must not leak into the international catalog: %v", ids)
	}
}

func TestQwenDefaultContext(t *testing.T) {
	cfg := map[string]any{
		"200K": map[string]any{"token_count": float64(200000)},
		"400K": map[string]any{"token_count": float64(400000)},
		"1M":   map[string]any{"token_count": float64(1000000), "is_default": true},
	}
	if got := qwenDefaultContext(cfg, 0); got != 1000000 {
		t.Fatalf("default context = %d, want 1000000", got)
	}
	// No default flag: take the largest available.
	cfg2 := map[string]any{"200K": map[string]any{"token_count": float64(200000)}, "400K": map[string]any{"token_count": float64(400000)}}
	if got := qwenDefaultContext(cfg2, 0); got != 400000 {
		t.Fatalf("max context = %d, want 400000", got)
	}
	if got := qwenDefaultContext(nil, 123); got != 123 {
		t.Fatalf("fallback = %d, want 123", got)
	}
}

func TestQwenIntlResolveTier(t *testing.T) {
	if got := qwenResolveTierForProduct(config.ProductQwenWorkIntl, "qwork-auto"); got != "qwork-auto" {
		t.Fatalf("qwork-auto resolved to %q", got)
	}
	if got := qwenResolveTierForProduct(config.ProductQwenWorkIntl, "qwork-advanced"); got != "qwork-advanced" {
		t.Fatalf("qwork-advanced resolved to %q", got)
	}
	if got := qwenResolveTierForProduct(config.ProductQwenWorkIntl, ""); got != "qwork-auto" {
		t.Fatalf("empty intl model resolved to %q", got)
	}
	// Domestic resolution must stay unchanged.
	if got := qwenResolveTierForProduct(config.ProductQwenWork, "qwenwork-advanced"); got != "pro" {
		t.Fatalf("domestic alias resolved to %q", got)
	}
}

func TestQwenGatewayPerProduct(t *testing.T) {
	if got := qwenGatewayFor(config.ProductQwenWork); got != "https://gateway.qwenwork.cn" {
		t.Fatalf("domestic gateway = %q", got)
	}
	if got := qwenGatewayFor(config.ProductQwenWorkIntl); got != "https://gateway.qwenwork.ai" {
		t.Fatalf("intl gateway = %q", got)
	}
	v, r := qwenClientVersions(config.ProductQwenWorkIntl)
	if v == "" || r == "" {
		t.Fatal("intl client version headers must be set")
	}
}

func TestQwenIntlLiveCatalogRequest(t *testing.T) {
	var gotPath, gotQuery, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotQuery = r.URL.RawQuery
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"chat":[],"qwork":[
			{"key":"qwork-auto","display_name":"Standard｜Qwen3.8-Flash","description":"Cost efficient","is_vl":true,"is_reasoning":false,"enable":true,"max_input_tokens":180000,"context_config":{"200K":{"token_count":200000},"1M":{"token_count":1000000,"is_default":true}}},
			{"key":"qwork-advanced","display_name":"Pro","description":"Balanced","is_vl":true,"is_reasoning":true,"enable":false,"max_input_tokens":180000,"context_config":{"400K":{"token_count":400000,"is_default":true}}}
		]}`))
	}))
	defer srv.Close()
	orig := qwenGatewayOverride
	qwenGatewayOverride = srv.URL
	defer func() { qwenGatewayOverride = orig }()

	c := &Client{HTTP: srv.Client()}
	models, src, err := c.FetchQwenModels(context.Background(), config.Account{
		Product: config.ProductQwenWorkIntl, Site: config.SiteGlobal, BearerToken: "t",
		UserID: "u1", UserName: "n", Email: "e@x.y",
	})
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if src != "qwenwork_intl_catalog" {
		t.Fatalf("source = %q, want live catalog", src)
	}
	if gotPath != "/algo/api/v2/model/list" || gotQuery != "Encode=1" {
		t.Fatalf("request path/query = %q %q", gotPath, gotQuery)
	}
	if !strings.HasPrefix(gotAuth, "Bearer COSY.") {
		t.Fatalf("model list must be Cosy-signed, got auth %q", gotAuth[:min(20, len(gotAuth))])
	}
	if len(models) != 2 {
		t.Fatalf("expected 2 tiers (enable flag must not filter), got %d: %+v", len(models), models)
	}
	if models[0].ID != "qwork-auto" || models[0].MaxInputTokens != 1000000 || models[0].SupportsReasoning {
		t.Fatalf("qwork-auto parsed wrong: %+v", models[0])
	}
	if models[0].Name != "Standard｜Qwen3.8-Flash" || !models[0].SupportsImages {
		t.Fatalf("qwork-auto name/vision wrong: %+v", models[0])
	}
	if models[1].ID != "qwork-advanced" || models[1].MaxInputTokens != 400000 || !models[1].SupportsReasoning {
		t.Fatalf("qwork-advanced parsed wrong: %+v", models[1])
	}
	for _, m := range models {
		if m.Product != config.ProductQwenWorkIntl || m.Site != config.SiteGlobal || m.Free {
			t.Fatalf("bad product/site/free: %+v", m)
		}
	}
}

func TestQwenDomesticLiveCatalogRequest(t *testing.T) {
	var gotPath, gotQuery, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotQuery = r.URL.RawQuery
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"qwork":[
			{"key":"qwen4-max","display_name":"Qwen4-Max","description":"强大出众，适合大型任务","is_vl":true,"is_reasoning":true,"enable":true,"max_input_tokens":1000000,"context_config":{"1M":{"is_default":true,"token_count":1000000},"20k":{"token_count":200000}},"price_factor":1.6},
			{"key":"minimax-m4","display_name":"MiniMax-M4","description":"实时对话","is_vl":true,"is_reasoning":true,"enable":true,"max_input_tokens":500000,"context_config":{"50K":{"is_default":true,"token_count":500000}},"price_factor":0.64},
			{"key":"kimi-k3.2-flash","display_name":"Kimi-K3.2-Flash","description":"更快、更省","is_vl":true,"is_reasoning":true,"enable":true,"max_input_tokens":999963,"context_config":{"1M":{"is_default":true,"token_count":999963}},"price_factor":0.35}
		]}`))
	}))
	defer srv.Close()

	orig := qwenDomesticGatewayOverride
	qwenDomesticGatewayOverride = srv.URL
	defer func() { qwenDomesticGatewayOverride = orig }()

	c := &Client{HTTP: srv.Client()}
	models, src, err := c.FetchQwenModels(context.Background(), config.Account{
		Product: config.ProductQwenWork, Site: config.SiteDomestic, BearerToken: "t",
		UserID: "u1", UserName: "n", Email: "e@x.y",
	})
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if src != "qwenwork_catalog" {
		t.Fatalf("source = %q, want live domestic catalog", src)
	}
	if gotPath != "/algo/api/v2/model/list" || gotQuery != "Encode=1" {
		t.Fatalf("path/query = %q %q", gotPath, gotQuery)
	}
	if !strings.HasPrefix(gotAuth, "Bearer COSY.") {
		t.Fatal("domestic model list must be Cosy-signed")
	}
	if len(models) != 3 {
		t.Fatalf("expected 3 models, got %d", len(models))
	}
	byID := map[string]config.ModelInfo{}
	for _, m := range models {
		byID[m.ID] = m
		if m.Product != config.ProductQwenWork || m.Site != config.SiteDomestic || m.Free {
			t.Fatalf("wrong product/site/free: %+v", m)
		}
		if !m.SupportsReasoning || !m.SupportsImages {
			t.Fatalf("capabilities not read from upstream: %+v", m)
		}
	}
	if byID["qwen4-max"].MaxInputTokens != 1000000 {
		t.Errorf("qwen4-max ctx = %d, want 1000000", byID["qwen4-max"].MaxInputTokens)
	}
	if byID["minimax-m4"].MaxInputTokens != 500000 {
		t.Errorf("minimax-m4 ctx = %d, want 500000", byID["minimax-m4"].MaxInputTokens)
	}
	if byID["kimi-k3.2-flash"].MaxInputTokens != 999963 {
		t.Errorf("kimi-k3.2-flash ctx = %d, want 999963", byID["kimi-k3.2-flash"].MaxInputTokens)
	}
	if byID["qwen4-max"].Name != "Qwen4-Max" || byID["qwen4-max"].Description == "" {
		t.Errorf("name/desc not read from upstream: %+v", byID["qwen4-max"])
	}
}
