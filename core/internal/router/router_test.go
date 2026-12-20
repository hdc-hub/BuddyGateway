package router

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"buddy-gateway/internal/auth"
	"buddy-gateway/internal/config"
	"buddy-gateway/internal/upstream"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestConcurrentEnsureFreshTokenSingleRefresh(t *testing.T) {
	store, err := config.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	acc, err := store.UpsertAccount(config.Account{
		ID:             "wb_conc",
		Label:          "WorkBuddy",
		Product:        config.ProductWorkBuddy,
		Site:           config.SiteDomestic,
		Enabled:        true,
		BearerToken:    "old-bearer",
		RefreshToken:   "old-refresh",
		TokenExpiresAt: time.Now().Add(2 * time.Minute).UnixMilli(),
	})
	if err != nil {
		t.Fatalf("UpsertAccount: %v", err)
	}

	var calls atomic.Int32
	httpClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			calls.Add(1)
			time.Sleep(30 * time.Millisecond)
			body := `{"code":0,"data":{"accessToken":"new-bearer","refreshToken":"new-refresh","expiresIn":7200}}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(body)),
			}, nil
		}),
	}
	rtr := New(store, auth.NewClient(httpClient), &upstream.Client{HTTP: httpClient})

	const workers = 8
	var wg sync.WaitGroup
	results := make([]config.Account, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx] = rtr.ensureFreshToken(context.Background(), acc)
		}(i)
	}
	wg.Wait()

	if got := calls.Load(); got != 1 {
		t.Fatalf("expected exactly 1 refresh HTTP call, got %d", got)
	}
	for i, res := range results {
		if res.BearerToken != "new-bearer" || res.RefreshToken != "new-refresh" {
			t.Fatalf("worker %d got stale tokens: %+v", i, res)
		}
	}
}

func TestWorkBuddyAIExposesAllNonExcludedModels(t *testing.T) {
	store, err := config.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	_, err = store.UpsertAccount(config.Account{
		ID:          "cb_full",
		Label:       "WorkBuddy AI",
		Product:     config.ProductCodeBuddy,
		Site:        config.SiteGlobal,
		Enabled:     true,
		BearerToken: "tok",
		Models: []config.ModelInfo{
			{ID: "hy4flash-free", UpstreamID: "hy4flash-free", Name: "HY4 Flash", Product: config.ProductCodeBuddy, Site: config.SiteGlobal},
			{ID: "deepseek-v4.1-flash", UpstreamID: "deepseek-v4.1-flash", Name: "DS V4.1", Product: config.ProductCodeBuddy, Site: config.SiteGlobal},
			{ID: "gpt-6-astra", UpstreamID: "gpt-6-astra", Name: "GPT-6 Astra", Product: config.ProductCodeBuddy, Site: config.SiteGlobal},
			{ID: "gpt-5.6-sol", UpstreamID: "gpt-5.6-sol", Name: "GPT-5.6 Sol", Product: config.ProductCodeBuddy, Site: config.SiteGlobal},
			{ID: "gemini-4-hydrogen", UpstreamID: "gemini-4-hydrogen", Name: "Gemini 4", Product: config.ProductCodeBuddy, Site: config.SiteGlobal},
			{ID: "auto", UpstreamID: "auto", Name: "Auto", Product: config.ProductCodeBuddy, Site: config.SiteGlobal},
		},
	})
	if err != nil {
		t.Fatalf("UpsertAccount: %v", err)
	}

	rtr := New(store, auth.NewClient(nil), upstream.NewClient())
	group := rtr.ChannelModelsFor(config.ProductCodeBuddy)
	if group.ChatTotal != 5 {
		t.Fatalf("expected 5 chat models on WorkBuddy AI (all non-excluded), got %d: %+v", group.ChatTotal, group.Chat)
	}
	if group.StaticExcluded != 1 {
		t.Fatalf("expected 1 static-excluded model ('auto'), got %d", group.StaticExcluded)
	}
	for _, want := range []string{"gpt-6-astra", "gpt-5.6-sol", "gemini-4-hydrogen"} {
		if _, err := rtr.SelectChannelAccount(context.Background(), config.ProductCodeBuddy, want, false); err != nil {
			t.Fatalf("SelectChannelAccount(%s) failed: %v", want, err)
		}
	}
}

func TestChatWithAuthRetryRecoversAndMarksRevokedAccount(t *testing.T) {
	store, err := config.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	acc, err := store.UpsertAccount(config.Account{
		ID:             "wb_401",
		Label:          "WorkBuddy",
		Product:        config.ProductWorkBuddy,
		Site:           config.SiteDomestic,
		Enabled:        true,
		BearerToken:    "stale-bearer",
		RefreshToken:   "rt-1",
		TokenExpiresAt: time.Now().Add(24 * time.Hour).UnixMilli(),
	})
	if err != nil {
		t.Fatalf("UpsertAccount: %v", err)
	}

	// Case 1: 401 -> refresh succeeds -> retry succeeds.
	httpClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if strings.Contains(r.URL.Path, "/token/refresh") {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(`{"code":0,"data":{"accessToken":"fresh-bearer","refreshToken":"rt-2","expiresIn":3600}}`)),
				}, nil
			}
			if r.Header.Get("Authorization") == "Bearer stale-bearer" {
				return &http.Response{
					StatusCode: http.StatusUnauthorized,
					Header: http.Header{
						"Www-Authenticate": []string{`Bearer error="invalid_token", error_description="Session expired"`},
					},
					Body: io.NopCloser(strings.NewReader(`<html>401</html>`)),
				}, nil
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader("data: {\"choices\":[{\"delta\":{\"content\":\"OK\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")),
			}, nil
		}),
	}
	rtr := New(store, auth.NewClient(httpClient), &upstream.Client{HTTP: httpClient})
	res, err := rtr.ChatWithAuthRetry(context.Background(), upstream.ChatRequest{
		Account:  acc,
		Model:    "hy4std",
		Messages: []map[string]any{{"role": "user", "content": "hi"}},
	}, nil)
	if err != nil || res.Content != "OK" {
		t.Fatalf("expected retry to succeed after refresh, got res=%+v err=%v", res, err)
	}

	// Case 2: 401 -> refresh fails (revoked) -> account LastError is persisted.
	acc2, _ := store.GetAccount(acc.ID)
	httpClientFail := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if strings.Contains(r.URL.Path, "/token/refresh") {
				return &http.Response{
					StatusCode: http.StatusBadRequest,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(`{"error":"invalid_grant","error_description":"Session not active"}`)),
				}, nil
			}
			return &http.Response{
				StatusCode: http.StatusUnauthorized,
				Header: http.Header{
					"Www-Authenticate": []string{`Bearer error="invalid_token", error_description="Session has been revoked, please login again"`},
				},
				Body: io.NopCloser(strings.NewReader(`<html>401</html>`)),
			}, nil
		}),
	}
	rtr2 := New(store, auth.NewClient(httpClientFail), &upstream.Client{HTTP: httpClientFail})
	_, err = rtr2.ChatWithAuthRetry(context.Background(), upstream.ChatRequest{
		Account:  acc2,
		Model:    "hy4std",
		Messages: []map[string]any{{"role": "user", "content": "hi"}},
	}, nil)
	if err == nil {
		t.Fatal("expected error when refresh fails")
	}
	after, _ := store.GetAccount(acc.ID)
	if !strings.Contains(after.LastError, "token refresh failed") {
		t.Fatalf("expected LastError to record refresh failure for UI re-login, got %q", after.LastError)
	}
}
