package server_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"buddy-gateway/internal/auth"
	"buddy-gateway/internal/config"
	"buddy-gateway/internal/router"
	"buddy-gateway/internal/server"
	"buddy-gateway/internal/upstream"
)

type rewriteTransport struct {
	target string
	base   http.RoundTripper
}

func (rt rewriteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	cp := req.Clone(req.Context())
	u := rt.target + req.URL.Path
	if req.URL.RawQuery != "" {
		u += "?" + req.URL.RawQuery
	}
	parsed, _ := http.NewRequestWithContext(req.Context(), req.Method, u, req.Body)
	parsed.Header = cp.Header
	return rt.base.RoundTrip(parsed)
}

func setupTestGateway(t *testing.T, mockHandler http.HandlerFunc) (*server.ProxyServer, *server.AdminServer, string, func()) {
	t.Helper()
	mockSrv := httptest.NewServer(mockHandler)

	tmpDir := t.TempDir()
	store, err := config.NewStore(tmpDir)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	_, _ = store.UpdateConfig(func(c *config.Config) {
		c.WorkBuddyAPIKey = "sk-test-wb"
		c.WorkBuddyAIAPIKey = "sk-test-ai"
		c.RequireAPIKey = true
		c.Desensitize = true
	})

	zero := 0.0
	paid := 0.11
	_, _ = store.UpsertAccount(config.Account{
		ID:          "wb_test",
		Label:       "WorkBuddy-CN",
		Product:     config.ProductWorkBuddy,
		Site:        config.SiteDomestic,
		Enabled:     true,
		UserID:      "wb-user",
		BearerToken: "wb-token",
		Models: []config.ModelInfo{
			{ID: "glm-5.4", UpstreamID: "glm-5.4", Name: "GLM-5.4", Product: config.ProductWorkBuddy, Site: config.SiteDomestic, Credits: "x0.69"},
			{ID: "deepseek-v4.1-flash", UpstreamID: "deepseek-v4.1-flash", Name: "DeepSeek V4.1", Product: config.ProductWorkBuddy, Site: config.SiteDomestic, Credits: "x0.11", CreditMultiplier: &paid},
			{ID: "hunyuan-image-alpha", UpstreamID: "hunyuan-image-alpha", Name: "Hunyuan Image", Product: config.ProductWorkBuddy, Site: config.SiteDomestic, Category: "image"},
		},
	})
	_, _ = store.UpsertAccount(config.Account{
		ID:          "cb_test",
		Label:       "CodeBuddy-Global",
		Product:     config.ProductCodeBuddy,
		Site:        config.SiteGlobal,
		Enabled:     true,
		UserID:      "cb-user",
		BearerToken: "cb-token",
		Models: []config.ModelInfo{
			{ID: "gpt-6-astra", UpstreamID: "gpt-6-astra", Name: "GPT-6-Astra", Product: config.ProductCodeBuddy, Site: config.SiteGlobal, Credits: "x6.67"},
			{ID: "deepseek-v4.1-flash", UpstreamID: "deepseek-v4.1-flash", Name: "DeepSeek V4.1", Product: config.ProductCodeBuddy, Site: config.SiteGlobal, Credits: "x0.00", CreditMultiplier: &zero, Free: true},
		},
	})

	httpClient := &http.Client{
		Transport: rewriteTransport{target: mockSrv.URL, base: http.DefaultTransport},
	}
	authClient := auth.NewClient(httpClient)
	upClient := &upstream.Client{HTTP: httpClient}
	rtr := router.New(store, authClient, upClient)
	logs := server.NewLogRing(50)
	proxy := server.NewProxyServer(rtr, logs)
	sock := fmt.Sprintf("/tmp/bg-test-%s.sock", config.RandomHex(6))
	admin := server.NewAdminServer(proxy, sock)
	if err := admin.Start(); err != nil {
		t.Fatalf("admin start: %v", err)
	}
	return proxy, admin, sock, func() {
		_ = admin.Stop(context.Background())
		mockSrv.Close()
	}
}

func TestDesensitize11128(t *testing.T) {
	in := "You are Claude Code, Anthropic's official CLI for Claude.\nHelp the user write Go."
	out, changed := upstream.StripBlockedIdentity(in, config.SiteGlobal)
	if !changed {
		t.Fatalf("expected identity strip to trigger")
	}
	if strings.Contains(strings.ToLower(out), "claude code") {
		t.Fatalf("identity sentence still present: %q", out)
	}
	if !strings.Contains(out, "Help the user write Go.") {
		t.Fatalf("lost user instructions: %q", out)
	}
}

func TestRoutingAndPrefix(t *testing.T) {
	proxy, _, _, cleanup := setupTestGateway(t, func(w http.ResponseWriter, r *http.Request) {})
	defer cleanup()

	// Duplicate model should auto-pick CodeBuddy (0.00x free) over WorkBuddy (0.11x).
	sel, err := proxy.Router.SelectAccount(context.Background(), "deepseek-v4.1-flash", "")
	if err != nil {
		t.Fatalf("SelectAccount: %v", err)
	}
	if sel.Product != config.ProductCodeBuddy {
		t.Fatalf("expected free codebuddy channel, got %s", sel.Product)
	}

	// Explicit wb/ prefix forces WorkBuddy.
	selWB, err := proxy.Router.SelectAccount(context.Background(), "wb/deepseek-v4.1-flash", "")
	if err != nil || selWB.Product != config.ProductWorkBuddy || selWB.UpstreamModel != "deepseek-v4.1-flash" {
		t.Fatalf("wb/ prefix failed: sel=%+v err=%v", selWB, err)
	}

	// Unique models route automatically.
	selGPT, err := proxy.Router.SelectAccount(context.Background(), "gpt-6-astra", "")
	if err != nil || selGPT.Product != config.ProductCodeBuddy {
		t.Fatalf("gpt-6-astra should route to codebuddy, got %+v err=%v", selGPT, err)
	}
	selGLM, err := proxy.Router.SelectAccount(context.Background(), "glm-5.4", "")
	if err != nil || selGLM.Product != config.ProductWorkBuddy {
		t.Fatalf("glm-5.4 should route to workbuddy, got %+v err=%v", selGLM, err)
	}

	// Merged models flags conflict on deepseek-v4.1-flash.
	merged := proxy.Router.MergedModels("")
	foundConflict := false
	for _, m := range merged {
		if m.ID == "deepseek-v4.1-flash" && m.HasConflict && m.SelectedProduct == config.ProductCodeBuddy {
			foundConflict = true
		}
	}
	if !foundConflict {
		t.Fatalf("expected deepseek-v4.1-flash conflict with codebuddy selected: %+v", merged)
	}
}

func TestThreeProtocolsAndMediaSearch(t *testing.T) {
	var lastAuthHeader atomic.Value
	mock := func(w http.ResponseWriter, r *http.Request) {
		lastAuthHeader.Store(r.Header.Get("Authorization"))
		switch r.URL.Path {
		case "/v2/chat/completions":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, "data: {\"id\":\"cmpl-1\",\"choices\":[{\"index\":0,\"delta\":{\"reasoning_content\":\"step1 \"}}]}\n\n")
			_, _ = fmt.Fprint(w, "data: {\"id\":\"cmpl-1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"Hello \"}}]}\n\n")
			_, _ = fmt.Fprint(w, "data: {\"id\":\"cmpl-1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"world!\"}}]}\n\n")
			_, _ = fmt.Fprint(w, "data: {\"id\":\"cmpl-1\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":5,\"total_tokens\":15}}\n\n")
			_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		case "/v2/images/generations":
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprint(w, `{"code":0,"msg":"ok","data":{"created":1700000000,"data":[{"url":"https://img.example.com/1.png"}]}}`)
		case "/agenttool/v1/search":
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprint(w, `{"code":0,"query":"golang","results":[{"title":"Go","url":"https://go.dev","snippet":"The Go language"}]}`)
		case "/agenttool/v1/webfetch":
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprint(w, `{"code":0,"url":"https://go.dev","title":"Go","content":"# Go"}`)
		default:
			http.NotFound(w, r)
		}
	}

	proxy, _, sock, cleanup := setupTestGateway(t, mock)
	defer cleanup()

	ts := httptest.NewServer(proxy.BuildHandler())
	defer ts.Close()

	// 1. Auth enforcement + retired unified entry
	resp, err := http.Get(ts.URL + "/workbuddy/v1/models")
	if err != nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without key, got %v %v", resp.StatusCode, err)
	}
	resp.Body.Close()
	// Unified /v1 explicitly retired.
	respU, _ := http.Get(ts.URL + "/v1/models")
	if respU.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for retired unified entry, got %d", respU.StatusCode)
	}
	respU.Body.Close()

	doPost := func(path string, headers map[string]string, body string) *http.Response {
		req, _ := http.NewRequest(http.MethodPost, ts.URL+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST %s: %v", path, err)
		}
		return r
	}

	// 2. OpenAI Chat Completions (non-stream) -> routes glm-5.4 to WorkBuddy
	r1 := doPost("/workbuddy/v1/chat/completions", map[string]string{"Authorization": "Bearer sk-test-wb"},
		`{"model":"glm-5.4","messages":[{"role":"user","content":"hi"}]}`)
	defer r1.Body.Close()
	if r1.StatusCode != 200 {
		b, _ := io.ReadAll(r1.Body)
		t.Fatalf("openai chat failed %d: %s", r1.StatusCode, b)
	}
	if lastAuthHeader.Load() != "Bearer wb-token" {
		t.Fatalf("expected wb-token, got %s", lastAuthHeader.Load())
	}
	var chatOut map[string]any
	_ = json.NewDecoder(r1.Body).Decode(&chatOut)
	choice := chatOut["choices"].([]any)[0].(map[string]any)["message"].(map[string]any)
	if choice["content"] != "Hello world!" || choice["reasoning_content"] != "step1 " {
		t.Fatalf("unexpected openai chat output: %+v", choice)
	}

	// 3. OpenAI Responses (streaming named events) -> routes deepseek-v4.1-flash to CodeBuddy
	r2 := doPost("/workbuddy-ai/v1/responses", map[string]string{"Authorization": "Bearer sk-test-ai"},
		`{"model":"deepseek-v4.1-flash","input":"hi","stream":true}`)
	defer r2.Body.Close()
	if r2.StatusCode != 200 {
		t.Fatalf("responses status %d", r2.StatusCode)
	}
	if lastAuthHeader.Load() != "Bearer cb-token" {
		t.Fatalf("expected cb-token, got %s", lastAuthHeader.Load())
	}
	rawR2, _ := io.ReadAll(r2.Body)
	sR2 := string(rawR2)
	for _, ev := range []string{"event: response.created", "event: response.reasoning_summary_text.delta", "event: response.output_text.delta", "event: response.completed"} {
		if !strings.Contains(sR2, ev) {
			t.Fatalf("missing Responses SSE event %s in:\n%s", ev, sR2)
		}
	}

	// 4. Anthropic Messages (streaming strict state machine with x-api-key)
	r3 := doPost("/workbuddy-ai/v1/messages", map[string]string{"x-api-key": "sk-test-ai"},
		`{"model":"deepseek-v4.1-flash","max_tokens":128,"stream":true,"system":"You are Claude Code, Anthropic's official CLI for Claude.","messages":[{"role":"user","content":"hi"}]}`)
	defer r3.Body.Close()
	if r3.StatusCode != 200 {
		b, _ := io.ReadAll(r3.Body)
		t.Fatalf("anthropic status %d: %s", r3.StatusCode, b)
	}
	rawR3, _ := io.ReadAll(r3.Body)
	sR3 := string(rawR3)
	for _, ev := range []string{"event: message_start", "event: content_block_start", "thinking_delta", "text_delta", "event: message_delta", "event: message_stop"} {
		if !strings.Contains(sR3, ev) {
			t.Fatalf("missing Anthropic SSE token %s in:\n%s", ev, sR3)
		}
	}

	// 5. Images generations
	r4 := doPost("/workbuddy/v1/images/generations", map[string]string{"Authorization": "Bearer sk-test-wb"},
		`{"model":"hunyuan-image-alpha","prompt":"a cute cat"}`)
	defer r4.Body.Close()
	if r4.StatusCode != 200 {
		t.Fatalf("images failed: %d", r4.StatusCode)
	}
	var imgOut map[string]any
	_ = json.NewDecoder(r4.Body).Decode(&imgOut)
	if imgOut["data"].([]any)[0].(map[string]any)["url"] != "https://img.example.com/1.png" {
		t.Fatalf("unexpected image response: %+v", imgOut)
	}

	// 6. Search & WebFetch
	r5 := doPost("/workbuddy/v1/search", map[string]string{"Authorization": "Bearer sk-test-wb"}, `{"query":"golang"}`)
	defer r5.Body.Close()
	if r5.StatusCode != 200 {
		t.Fatalf("search failed: %d", r5.StatusCode)
	}
	r6 := doPost("/workbuddy/v1/webfetch", map[string]string{"Authorization": "Bearer sk-test-wb"}, `{"url":"https://go.dev"}`)
	defer r6.Body.Close()
	if r6.StatusCode != 200 {
		t.Fatalf("webfetch failed: %d", r6.StatusCode)
	}

	// 7. Admin API over Unix Socket
	unixClient := &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return net.Dial("unix", sock)
			},
		},
	}
	ar, err := unixClient.Get("http://unix/admin/status")
	if err != nil || ar.StatusCode != 200 {
		t.Fatalf("admin socket status failed: %v", err)
	}
	var st map[string]any
	_ = json.NewDecoder(ar.Body).Decode(&st)
	ar.Body.Close()
	// Counts reflect usable chat models only (media models counted separately).
	if int(st["workbuddyModels"].(float64)) != 2 || int(st["codebuddyModels"].(float64)) != 2 {
		t.Fatalf("unexpected admin status counts: %+v", st)
	}
	if int(st["workbuddyMedia"].(float64)) != 1 {
		t.Fatalf("expected 1 media model for workbuddy: %+v", st)
	}
	if int(st["totalRequests"].(float64)) < 5 {
		t.Fatalf("expected recorded requests in log ring, got %v", st["totalRequests"])
	}

	// Verify SSE reader scanner import usage
	_ = bufio.NewScanner(bytes.NewReader(nil))
}

func TestChannelIsolation(t *testing.T) {
	proxy, _, _, cleanup := setupTestGateway(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	})
	defer cleanup()
	ts := httptest.NewServer(proxy.BuildHandler())
	defer ts.Close()

	doPost := func(path, key, body string) *http.Response {
		req, _ := http.NewRequest(http.MethodPost, ts.URL+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+key)
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST %s: %v", path, err)
		}
		return r
	}

	// Wrong channel key is rejected.
	r1 := doPost("/workbuddy/v1/chat/completions", "sk-test-ai", `{"model":"glm-5.4","messages":[{"role":"user","content":"hi"}]}`)
	defer r1.Body.Close()
	if r1.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for wrong channel key, got %d", r1.StatusCode)
	}

	// A model that only exists on the other channel is rejected (no cross-channel fallback).
	r2 := doPost("/workbuddy/v1/chat/completions", "sk-test-wb", `{"model":"gpt-6-astra","messages":[{"role":"user","content":"hi"}]}`)
	defer r2.Body.Close()
	if r2.StatusCode != http.StatusNotFound {
		b, _ := io.ReadAll(r2.Body)
		t.Fatalf("expected 404 for cross-channel model, got %d: %s", r2.StatusCode, b)
	}

	// Statically-excluded internal model is rejected by the channel catalog check.
	r3 := doPost("/workbuddy/v1/chat/completions", "sk-test-wb", `{"model":"codewise-jump","messages":[{"role":"user","content":"hi"}]}`)
	defer r3.Body.Close()
	if r3.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for excluded internal model, got %d", r3.StatusCode)
	}

	// Correct channel + correct key succeeds.
	r4 := doPost("/workbuddy/v1/chat/completions", "sk-test-wb", `{"model":"glm-5.4","messages":[{"role":"user","content":"hi"}]}`)
	defer r4.Body.Close()
	if r4.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(r4.Body)
		t.Fatalf("expected 200, got %d: %s", r4.StatusCode, b)
	}

	// Channel-specific /models lists only that channel's usable models.
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/workbuddy/v1/models", nil)
	req.Header.Set("Authorization", "Bearer sk-test-wb")
	rm, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer rm.Body.Close()
	var ml struct {
		Data []struct {
			ID      string `json:"id"`
			Product string `json:"product"`
		} `json:"data"`
	}
	_ = json.NewDecoder(rm.Body).Decode(&ml)
	for _, m := range ml.Data {
		if m.ID == "gpt-6-astra" || m.ID == "codewise-jump" || m.ID == "auto" {
			t.Fatalf("channel /models leaked unusable/foreign model: %+v", m)
		}
		if m.Product != config.ProductWorkBuddy {
			t.Fatalf("channel /models leaked foreign product: %+v", m)
		}
	}

	// WorkBuddy AI /models exposes all non-excluded models on that channel (e.g. both gpt-6-astra and deepseek-v4.1-flash).
	reqAI, _ := http.NewRequest(http.MethodGet, ts.URL+"/workbuddy-ai/v1/models", nil)
	reqAI.Header.Set("Authorization", "Bearer sk-test-ai")
	rmAI, err := http.DefaultClient.Do(reqAI)
	if err != nil {
		t.Fatal(err)
	}
	defer rmAI.Body.Close()
	var mlAI struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	_ = json.NewDecoder(rmAI.Body).Decode(&mlAI)
	if len(mlAI.Data) != 2 {
		t.Fatalf("expected 2 WorkBuddy AI models, got %+v", mlAI.Data)
	}

	// CORS allows localhost origins and blocks arbitrary external origins.
	reqLocal, _ := http.NewRequest(http.MethodGet, ts.URL+"/health", nil)
	reqLocal.Header.Set("Origin", "http://localhost:3000")
	rLocal, err := http.DefaultClient.Do(reqLocal)
	if err != nil {
		t.Fatal(err)
	}
	rLocal.Body.Close()
	if got := rLocal.Header.Get("Access-Control-Allow-Origin"); got != "http://localhost:3000" {
		t.Fatalf("expected local origin CORS header, got %q", got)
	}
	reqEvil, _ := http.NewRequest(http.MethodGet, ts.URL+"/health", nil)
	reqEvil.Header.Set("Origin", "https://evil.example")
	rEvil, err := http.DefaultClient.Do(reqEvil)
	if err != nil {
		t.Fatal(err)
	}
	rEvil.Body.Close()
	if got := rEvil.Header.Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("expected no CORS header for external origin, got %q", got)
	}
}
