package server

import (
	"buddy-gateway/internal/router"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"runtime/metrics"
	"strings"
	"sync"
	"time"

	"buddy-gateway/internal/config"
	"buddy-gateway/internal/upstream"
)

// AdminServer serves the local management API exclusively over a 0600 Unix domain socket.
type AdminServer struct {
	probeMu     sync.Mutex
	probeCancel context.CancelFunc
	progress    router.ProbeProgress
	probeID     string
	Proxy       *ProxyServer
	SocketPath  string
	srv         *http.Server
	ln          net.Listener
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
	mux.HandleFunc("PUT /admin/schedules/{product}", a.handleSchedule)
	mux.HandleFunc("GET /admin/schedules/{product}", func(w http.ResponseWriter, r *http.Request) {
		p := r.PathValue("product")
		if !config.IsKnownProduct(p) {
			http.Error(w, "unknown channel", 400)
			return
		}
		writeAdminJSON(w, 200, a.Proxy.Router.Store.Schedule(config.NormalizeProduct(p)))
	})
	mux.HandleFunc("GET /admin/balances", a.balances)
	mux.HandleFunc("GET /admin/usage", a.handleUsage)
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
	mux.HandleFunc("GET /admin/models/channels", a.handleGetChannelModels)
	mux.HandleFunc("GET /admin/models/probe", a.probeState)
	mux.HandleFunc("POST /admin/models/probe/stop", a.probeState)
	mux.HandleFunc("POST /admin/models/probe", a.handleProbeModels)
	mux.HandleFunc("DELETE /admin/models/probe", a.handleClearProbe)
	mux.HandleFunc("GET /admin/config", a.handleGetConfig)
	mux.HandleFunc("PUT /admin/config", a.handlePutConfig)

	a.ln = ln
	a.srv = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 15 * time.Second,
	}
	go func() { _ = a.srv.Serve(ln) }()
	return nil
}

func (a *AdminServer) Stop(ctx context.Context) error {
	a.probeMu.Lock()
	if a.probeCancel != nil {
		a.probeCancel()
	}
	a.probeMu.Unlock()
	defer func() { _ = os.Remove(a.SocketPath) }()
	if a.srv == nil {
		return nil
	}
	return a.srv.Shutdown(ctx)
}

func (a *AdminServer) handleStatus(w http.ResponseWriter, r *http.Request) {
	running, addr, lastErr := a.Proxy.State()
	cfg := a.Proxy.Router.Store.Config()
	groups := a.Proxy.Router.ChannelCounts()
	wbGroup := groups[config.ProductWorkBuddy]
	aiGroup := groups[config.ProductCodeBuddy]
	qwGroup := groups[config.ProductQwenWork]
	qwiGroup := groups[config.ProductQwenWorkIntl]

	samples := []metrics.Sample{{Name: "/memory/classes/total:bytes"}, {Name: "/memory/classes/heap/released:bytes"}}
	metrics.Read(samples)
	memMB := float64(samples[0].Value.Uint64()-samples[1].Value.Uint64()) / (1024 * 1024)

	writeAdminJSON(w, http.StatusOK, map[string]any{
		"usageWarning":         a.Proxy.Logs.Warning(),
		"running":              running,
		"address":              addr,
		"lastError":            lastErr,
		"uptimeSeconds":        int64(time.Since(a.Proxy.StartedAt).Seconds()),
		"memoryMB":             memMB,
		"totalRequests":        a.Proxy.Logs.TotalRequests.Load(),
		"successRequests":      a.Proxy.Logs.SuccessRequests.Load(),
		"totalPromptTokens":    a.Proxy.Logs.TotalPromptTok.Load(),
		"totalOutputTokens":    a.Proxy.Logs.TotalOutputTok.Load(),
		"workbuddyAccounts":    wbGroup.Accounts,
		"codebuddyAccounts":    aiGroup.Accounts,
		"qwenworkAccounts":     qwGroup.Accounts,
		"qwenworkIntlAccounts": qwiGroup.Accounts,
		"workbuddyModels":      wbGroup.Chat,
		"codebuddyModels":      aiGroup.Chat,
		"qwenworkModels":       qwGroup.Chat,
		"qwenworkIntlModels":   qwiGroup.Chat,
		"workbuddyMedia":       wbGroup.Media,
		"codebuddyMedia":       aiGroup.Media,
		"qwenworkMedia":        qwGroup.Media,
		"qwenworkIntlMedia":    qwiGroup.Media,
		"workbuddyExcluded":    wbGroup.Excluded,
		"codebuddyExcluded":    aiGroup.Excluded,
		"qwenworkExcluded":     qwGroup.Excluded,
		"qwenworkIntlExcluded": qwiGroup.Excluded,
		"mergedModels":         wbGroup.Chat + aiGroup.Chat + qwGroup.Chat + qwiGroup.Chat,
		"config":               cfg,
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
	res, sess, err := a.Proxy.Router.Auth.Poll(ctx, sessionID)
	if err != nil {
		writeAdminJSON(w, http.StatusBadGateway, map[string]any{"status": "error", "message": err.Error()})
		return
	}
	if res.Status == "success" && res.Account != nil {
		saved, created, err := a.Proxy.Router.Store.SaveLogin(*res.Account, sess.Label == "")
		if err != nil {
			writeAdminJSON(w, http.StatusInternalServerError, map[string]any{"status": "error", "message": err.Error()})
			return
		}
		// Immediately fetch models + credits (up to 20s) so the UI displays the full catalog right after login.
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
			"created": created,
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
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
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
	if !a.Proxy.Router.CanTest(acc, body.Model) {
		http.Error(w, "该账号暂不可测试此模型", 409)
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

func (a *AdminServer) handleGetChannelModels(w http.ResponseWriter, r *http.Request) {
	groups, statuses := a.Proxy.Router.ChannelCatalogs()
	product := r.URL.Query().Get("product")
	quick, full := 0, 0
	if config.IsKnownProduct(product) {
		quick = len(a.Proxy.Router.PlanProbe(product, "", false))
		full = len(a.Proxy.Router.PlanProbe(product, "", true))
	}
	wb := groups[config.ProductWorkBuddy]
	ai := groups[config.ProductCodeBuddy]
	qw := groups[config.ProductQwenWork]
	qwi := groups[config.ProductQwenWorkIntl]
	writeAdminJSON(w, http.StatusOK, map[string]any{
		"workbuddy":     wb,
		"workbuddyAi":   ai,
		"qwenwork":      qw,
		"qwenworkIntl":  qwi,
		"probeStatuses": statuses,
		"quickCount":    quick,
		"fullCount":     full,
		"byAccount":     a.Proxy.Router.AccountCatalogs(product),
	})
}

func (a *AdminServer) probeState(w http.ResponseWriter, r *http.Request) {
	a.probeMu.Lock()
	defer a.probeMu.Unlock()
	if r.URL.Query().Get("id") != a.probeID || a.probeCancel == nil {
		writeAdminJSON(w, 200, router.ProbeProgress{})
		return
	}
	if r.Method == "POST" {
		a.probeCancel()
	}
	writeAdminJSON(w, 200, a.progress)
}
func (a *AdminServer) handleProbeModels(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Product, Model, ID string
		Full               bool
		Expected           int
	}
	if json.NewDecoder(r.Body).Decode(&body) != nil || !config.IsKnownProduct(body.Product) {
		http.Error(w, "invalid channel", 400)
		return
	}
	tasks := a.Proxy.Router.PlanProbe(config.NormalizeProduct(body.Product), strings.TrimSpace(body.Model), body.Full)
	if len(tasks) == 0 || (body.Expected > 0 && body.Expected != len(tasks)) {
		http.Error(w, "可探测数量已变化，请刷新后重新确认", 409)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Minute)
	defer cancel()
	a.probeMu.Lock()
	if a.probeCancel != nil {
		a.probeMu.Unlock()
		http.Error(w, "探测正在进行", 409)
		return
	}
	a.probeCancel = cancel
	a.probeID = body.ID
	a.progress = router.ProbeProgress{Total: len(tasks)}
	a.probeMu.Unlock()
	defer func() { a.probeMu.Lock(); a.probeCancel = nil; a.probeMu.Unlock() }()
	outcomes, err := a.Proxy.Router.RunProbe(ctx, tasks, func(p router.ProbeProgress) {
		a.probeMu.Lock()
		a.progress = p
		a.probeMu.Unlock()
	})
	if err != nil && err != context.Canceled {
		http.Error(w, "探测超时或无法保存结果", 500)
		return
	}
	writeAdminJSON(w, 200, map[string]any{"ok": true, "stopped": err != nil, "outcomes": outcomes, "progress": a.progress})
}

func (a *AdminServer) handleClearProbe(w http.ResponseWriter, r *http.Request) {
	a.probeMu.Lock()
	defer a.probeMu.Unlock()
	if a.probeCancel != nil {
		http.Error(w, "请先停止探测", 409)
		return
	}
	product := strings.TrimSpace(r.URL.Query().Get("product"))
	var err error
	if product != "" {
		err = a.Proxy.Router.Store.ClearProductModelStatuses(product)
	} else {
		err = a.Proxy.Router.Store.ClearModelStatuses(strings.TrimSpace(r.URL.Query().Get("accountId")))
	}
	if err != nil {
		http.Error(w, "无法清除探测结果", 500)
		return
	}
	writeAdminJSON(w, 200, map[string]bool{"ok": true})
}

func (a *AdminServer) handleGetConfig(w http.ResponseWriter, r *http.Request) {
	writeAdminJSON(w, http.StatusOK, a.Proxy.Router.Store.Config())
}

func (a *AdminServer) handlePutConfig(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Port                  *int    `json:"port"`
		Desensitize           *bool   `json:"desensitize"`
		RequireAPIKey         *bool   `json:"requireApiKey"`
		RotateAPIKey          bool    `json:"rotateApiKey"`
		RotateWorkBuddyKey    bool    `json:"rotateWorkBuddyKey"`
		RotateWorkBuddyAIKey  bool    `json:"rotateWorkBuddyAiKey"`
		RotateQwenWorkKey     bool    `json:"rotateQwenworkKey"`
		RotateQwenWorkIntlKey bool    `json:"rotateQwenworkIntlKey"`
		APIKey                *string `json:"apiKey"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid JSON"})
		return
	}
	cfg, err := a.Proxy.configure(body.Port, func(c *config.Config) {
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
		if body.RotateQwenWorkIntlKey {
			c.QwenWorkIntlAPIKey = config.NewChannelAPIKey("qwi")
		}
	})
	if err != nil {
		writeAdminJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeAdminJSON(w, http.StatusOK, map[string]any{"ok": true, "config": cfg})
}

func writeAdminJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (a *AdminServer) handleSchedule(w http.ResponseWriter, r *http.Request) {
	var p config.Schedule
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
		writeAdminJSON(w, 400, map[string]string{"error": "invalid schedule"})
		return
	}
	product := r.PathValue("product")
	saved, err := a.Proxy.Router.Store.SaveSchedule(product, p)
	if err != nil {
		writeAdminJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	writeAdminJSON(w, 200, saved)
}
