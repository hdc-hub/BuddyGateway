package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"runtime"
	"strings"
	"time"

	"buddy-gateway/internal/config"
	"buddy-gateway/internal/upstream"
)

// AdminServer serves the local management API exclusively over a 0600 Unix domain socket.
type AdminServer struct {
	Proxy      *ProxyServer
	SocketPath string
	srv        *http.Server
	ln         net.Listener
}

func NewAdminServer(proxy *ProxyServer, socketPath string) *AdminServer {
	return &AdminServer{
		Proxy:      proxy,
		SocketPath: socketPath,
	}
}

func (a *AdminServer) Start() error {
	_ = os.Remove(a.SocketPath)
	ln, err := net.Listen("unix", a.SocketPath)
	if err != nil {
		return fmt.Errorf("listen unix socket %s: %w", a.SocketPath, err)
	}
	_ = os.Chmod(a.SocketPath, 0o600)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /admin/status", a.handleStatus)
	mux.HandleFunc("POST /admin/proxy/start", a.handleProxyStart)
	mux.HandleFunc("POST /admin/proxy/stop", a.handleProxyStop)
	mux.HandleFunc("GET /admin/accounts", a.handleListAccounts)
	mux.HandleFunc("POST /admin/oauth/start", a.handleOAuthStart)
	mux.HandleFunc("GET /admin/oauth/poll", a.handleOAuthPoll)
	mux.HandleFunc("POST /admin/accounts/{id}/sync", a.handleAccountSync)
	mux.HandleFunc("POST /admin/accounts/{id}/toggle", a.handleAccountToggle)
	mux.HandleFunc("POST /admin/accounts/{id}/test", a.handleAccountTest)
	mux.HandleFunc("DELETE /admin/accounts/{id}", a.handleAccountDelete)
	mux.HandleFunc("GET /admin/routing", a.handleGetRouting)
	mux.HandleFunc("PUT /admin/routing", a.handlePutRouting)
	mux.HandleFunc("GET /admin/models/channels", a.handleGetChannelModels)
	mux.HandleFunc("POST /admin/models/probe", a.handleProbeModels)
	mux.HandleFunc("DELETE /admin/models/probe", a.handleClearProbe)
	mux.HandleFunc("GET /admin/config", a.handleGetConfig)
	mux.HandleFunc("PUT /admin/config", a.handlePutConfig)
	mux.HandleFunc("GET /admin/logs", a.handleGetLogs)
	mux.HandleFunc("DELETE /admin/logs", a.handleClearLogs)

	a.ln = ln
	a.srv = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 15 * time.Second,
	}
	go func() { _ = a.srv.Serve(ln) }()
	return nil
}

func (a *AdminServer) Stop(ctx context.Context) error {
	defer func() { _ = os.Remove(a.SocketPath) }()
	if a.srv == nil {
		return nil
	}
	return a.srv.Shutdown(ctx)
}

func (a *AdminServer) handleStatus(w http.ResponseWriter, r *http.Request) {
	running, addr, lastErr := a.Proxy.State()
	cfg := a.Proxy.Router.Store.Config()
	accounts := a.Proxy.Router.Store.Accounts()

	wbAcc, cbAcc, qwAcc := 0, 0, 0
	for _, acc := range accounts {
		switch acc.Product {
		case config.ProductWorkBuddy:
			wbAcc++
		case config.ProductQwenWork:
			qwAcc++
		default:
			cbAcc++
		}
	}
	// Counts reflect usable (static-filtered, probe-aware) models, not raw catalog size.
	wbGroup := a.Proxy.Router.ChannelModelsFor(config.ProductWorkBuddy)
	aiGroup := a.Proxy.Router.ChannelModelsFor(config.ProductCodeBuddy)
	qwGroup := a.Proxy.Router.ChannelModelsFor(config.ProductQwenWork)

	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	memMB := float64(ms.Sys) / (1024 * 1024)

	writeAdminJSON(w, http.StatusOK, map[string]any{
		"running":           running,
		"address":           addr,
		"lastError":         lastErr,
		"uptimeSeconds":     int64(time.Since(a.Proxy.StartedAt).Seconds()),
		"memoryMB":          memMB,
		"totalRequests":     a.Proxy.Logs.TotalRequests.Load(),
		"successRequests":   a.Proxy.Logs.SuccessRequests.Load(),
		"totalPromptTokens": a.Proxy.Logs.TotalPromptTok.Load(),
		"totalOutputTokens": a.Proxy.Logs.TotalOutputTok.Load(),
		"workbuddyAccounts": wbAcc,
		"codebuddyAccounts": cbAcc,
		"qwenworkAccounts":  qwAcc,
		"workbuddyModels":   wbGroup.ChatTotal,
		"codebuddyModels":   aiGroup.ChatTotal,
		"qwenworkModels":    qwGroup.ChatTotal,
		"workbuddyMedia":    wbGroup.MediaTotal,
		"codebuddyMedia":    aiGroup.MediaTotal,
		"qwenworkMedia":     qwGroup.MediaTotal,
		"workbuddyExcluded": wbGroup.StaticExcluded + wbGroup.UnavailableN,
		"codebuddyExcluded": aiGroup.StaticExcluded + aiGroup.UnavailableN,
		"qwenworkExcluded":  qwGroup.StaticExcluded + qwGroup.UnavailableN,
		"mergedModels":      wbGroup.ChatTotal + aiGroup.ChatTotal + qwGroup.ChatTotal,
		"config":            cfg,
	})
}

func (a *AdminServer) handleProxyStart(w http.ResponseWriter, r *http.Request) {
	if err := a.Proxy.Start(); err != nil {
		writeAdminJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeAdminJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (a *AdminServer) handleProxyStop(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	_ = a.Proxy.Stop(ctx)
	writeAdminJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (a *AdminServer) handleListAccounts(w http.ResponseWriter, r *http.Request) {
	all := a.Proxy.Router.Store.Accounts()
	out := make([]config.PublicAccount, 0, len(all))
	for _, acc := range all {
		out = append(out, acc.Public())
	}
	writeAdminJSON(w, http.StatusOK, map[string]any{"accounts": out})
}

func (a *AdminServer) handleOAuthStart(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Product string `json:"product"`
		Site    string `json:"site"`
		Label   string `json:"label"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	sess, err := a.Proxy.Router.Auth.Start(ctx, body.Product, body.Site, body.Label)
	if err != nil {
		writeAdminJSON(w, http.StatusBadGateway, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeAdminJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"sessionId": sess.SessionID,
		"authUrl":   sess.AuthURL,
		"product":   sess.Product,
		"site":      sess.Site,
		"expiresAt": sess.ExpiresAt,
	})
}

func (a *AdminServer) handleOAuthPoll(w http.ResponseWriter, r *http.Request) {
	sessionID := strings.TrimSpace(r.URL.Query().Get("sessionId"))
	if sessionID == "" {
		writeAdminJSON(w, http.StatusBadRequest, map[string]any{"status": "error", "message": "sessionId is required"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	res, _, err := a.Proxy.Router.Auth.Poll(ctx, sessionID)
	if err != nil {
		writeAdminJSON(w, http.StatusBadGateway, map[string]any{"status": "error", "message": err.Error()})
		return
	}
	if res.Status == "success" && res.Account != nil {
		saved, err := a.Proxy.Router.Store.UpsertAccount(*res.Account)
		if err != nil {
			writeAdminJSON(w, http.StatusInternalServerError, map[string]any{"status": "error", "message": err.Error()})
			return
		}
		// Immediately fetch models + credits (up to 15s) so the UI displays the full catalog right after login.
		// Do not force a token refresh here: the OAuth exchange just issued a fresh
		// token, and an unnecessary rotation makes a lost response revoke the login.
		syncCtx, syncCancel := context.WithTimeout(context.Background(), 20*time.Second)
		synced, _ := a.Proxy.Router.SyncAccount(syncCtx, saved.ID, false)
		syncCancel()
		if synced.ID != "" {
			saved = synced
		}
		writeAdminJSON(w, http.StatusOK, map[string]any{
			"status":  "success",
			"message": "authenticated",
			"account": saved.Public(),
		})
		return
	}
	writeAdminJSON(w, http.StatusOK, map[string]any{
		"status":  res.Status,
		"message": res.Message,
	})
}

func (a *AdminServer) handleAccountSync(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	ctx, cancel := context.WithTimeout(r.Context(), 35*time.Second)
	defer cancel()
	acc, err := a.Proxy.Router.SyncAccount(ctx, id, true)
	if err != nil {
		writeAdminJSON(w, http.StatusBadGateway, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeAdminJSON(w, http.StatusOK, map[string]any{"ok": true, "account": acc.Public()})
}

func (a *AdminServer) handleAccountToggle(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var body struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid JSON"})
		return
	}
	acc, ok, err := a.Proxy.Router.Store.UpdateAccount(id, func(dst *config.Account) {
		dst.Enabled = body.Enabled
	})
	if err != nil {
		writeAdminJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if !ok {
		writeAdminJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "account not found"})
		return
	}
	writeAdminJSON(w, http.StatusOK, map[string]any{"ok": true, "account": acc.Public()})
}

func (a *AdminServer) handleAccountTest(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var body struct {
		Model string `json:"model"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	if strings.TrimSpace(body.Model) == "" {
		writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "model is required"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	acc, err := a.Proxy.Router.SelectForAccount(ctx, id)
	if err != nil {
		writeAdminJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	started := time.Now()
	res, err := a.Proxy.Router.ChatWithAuthRetry(ctx, upstream.ChatRequest{
		Account:       acc,
		Model:         body.Model,
		Messages:      []map[string]any{{"role": "user", "content": "Reply with just: OK"}},
		MaxTokens:     32,
		DefaultEffort: a.Proxy.Router.DefaultEffort(acc.ID, body.Model),
		Desensitize:   a.Proxy.Router.Store.Config().Desensitize,
	}, nil)
	if err != nil {
		writeAdminJSON(w, http.StatusOK, map[string]any{
			"ok":        false,
			"latencyMs": time.Since(started).Milliseconds(),
			"error":     err.Error(),
		})
		return
	}
	reply := strings.TrimSpace(res.Content)
	if reply == "" && res.Reasoning != "" {
		reply = "(thinking) " + strings.TrimSpace(res.Reasoning)
	}
	if len(reply) > 200 {
		reply = reply[:200] + "..."
	}
	writeAdminJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"latencyMs":    time.Since(started).Milliseconds(),
		"firstTokenMs": res.FirstTokenMs,
		"reply":        reply,
		"usage":        res.Usage,
	})
}

func (a *AdminServer) handleAccountDelete(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	ok, err := a.Proxy.Router.Store.DeleteAccount(id)
	if err != nil {
		writeAdminJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if !ok {
		writeAdminJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "account not found"})
		return
	}
	writeAdminJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (a *AdminServer) handleGetRouting(w http.ResponseWriter, r *http.Request) {
	models := a.Proxy.Router.MergedModels("")
	writeAdminJSON(w, http.StatusOK, map[string]any{
		"models":    models,
		"overrides": a.Proxy.Router.Store.Config().RouteOverrides,
	})
}

func (a *AdminServer) handlePutRouting(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Model  string `json:"model"`
		Target string `json:"target"` // "" (auto) | "workbuddy" | "codebuddy"
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.Model) == "" {
		writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "model is required"})
		return
	}
	cfg, err := a.Proxy.Router.Store.UpdateConfig(func(c *config.Config) {
		t := strings.TrimSpace(body.Target)
		if t == "" || t == "auto" {
			delete(c.RouteOverrides, body.Model)
		} else {
			c.RouteOverrides[body.Model] = config.NormalizeProduct(t)
		}
	})
	if err != nil {
		writeAdminJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeAdminJSON(w, http.StatusOK, map[string]any{"ok": true, "overrides": cfg.RouteOverrides})
}

func (a *AdminServer) handleGetChannelModels(w http.ResponseWriter, r *http.Request) {
	wb := a.Proxy.Router.ChannelModelsFor(config.ProductWorkBuddy)
	ai := a.Proxy.Router.ChannelModelsFor(config.ProductCodeBuddy)
	qw := a.Proxy.Router.ChannelModelsFor(config.ProductQwenWork)
	writeAdminJSON(w, http.StatusOK, map[string]any{
		"workbuddy":     wb,
		"workbuddyAi":   ai,
		"qwenwork":      qw,
		"probeStatuses": a.Proxy.Router.Store.ModelStatuses(),
	})
}

func (a *AdminServer) handleProbeModels(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Product string `json:"product"`
		Model   string `json:"model"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	product := config.NormalizeProduct(body.Product)
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
	defer cancel()
	outcomes, err := a.Proxy.Router.ProbeModels(ctx, product, strings.TrimSpace(body.Model))
	if err != nil {
		writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeAdminJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"outcomes": outcomes,
		"group":    a.Proxy.Router.ChannelModelsFor(product),
	})
}

func (a *AdminServer) handleClearProbe(w http.ResponseWriter, r *http.Request) {
	accID := strings.TrimSpace(r.URL.Query().Get("accountId"))
	_ = a.Proxy.Router.Store.ClearModelStatuses(accID)
	writeAdminJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (a *AdminServer) handleGetConfig(w http.ResponseWriter, r *http.Request) {
	writeAdminJSON(w, http.StatusOK, a.Proxy.Router.Store.Config())
}

func (a *AdminServer) handlePutConfig(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Port                 *int    `json:"port"`
		Desensitize          *bool   `json:"desensitize"`
		RequireAPIKey        *bool   `json:"requireApiKey"`
		RotateAPIKey         bool    `json:"rotateApiKey"`
		RotateWorkBuddyKey   bool    `json:"rotateWorkBuddyKey"`
		RotateWorkBuddyAIKey bool    `json:"rotateWorkBuddyAiKey"`
		RotateQwenWorkKey    bool    `json:"rotateQwenworkKey"`
		APIKey               *string `json:"apiKey"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid JSON"})
		return
	}
	oldPort := a.Proxy.Router.Store.Config().Port
	cfg, err := a.Proxy.Router.Store.UpdateConfig(func(c *config.Config) {
		if body.Port != nil && *body.Port > 0 && *body.Port <= 65535 {
			c.Port = *body.Port
		}
		if body.Desensitize != nil {
			c.Desensitize = *body.Desensitize
		}
		if body.RequireAPIKey != nil {
			c.RequireAPIKey = *body.RequireAPIKey
		}
		if body.RotateWorkBuddyKey {
			c.WorkBuddyAPIKey = config.NewChannelAPIKey("wb")
		}
		if body.RotateWorkBuddyAIKey {
			c.WorkBuddyAIAPIKey = config.NewChannelAPIKey("ai")
		}
		if body.RotateQwenWorkKey {
			c.QwenWorkAPIKey = config.NewChannelAPIKey("qw")
		}
	})
	if err != nil {
		writeAdminJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if cfg.Port != oldPort {
		running, _, _ := a.Proxy.State()
		if running {
			ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
			_ = a.Proxy.Restart(ctx)
			cancel()
		}
	}
	writeAdminJSON(w, http.StatusOK, map[string]any{"ok": true, "config": cfg})
}

func (a *AdminServer) handleGetLogs(w http.ResponseWriter, r *http.Request) {
	writeAdminJSON(w, http.StatusOK, map[string]any{
		"logs": a.Proxy.Logs.Snapshot(),
	})
}

func (a *AdminServer) handleClearLogs(w http.ResponseWriter, r *http.Request) {
	a.Proxy.Logs.Clear()
	writeAdminJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func writeAdminJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
