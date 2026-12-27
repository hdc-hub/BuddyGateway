package server

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"buddy-gateway/internal/config"
	"buddy-gateway/internal/protocol"
	"buddy-gateway/internal/router"
)

// LogRing is a fixed-capacity in-memory circular log buffer.
type LogRing struct {
	usage   *UsageDB
	mu      sync.RWMutex
	entries []protocol.LogEntry
	max     int

	TotalRequests   atomic.Int64
	SuccessRequests atomic.Int64
	TotalPromptTok  atomic.Int64
	TotalOutputTok  atomic.Int64
}

func NewLogRing(max int) *LogRing {
	if max <= 0 {
		max = config.MaxLogEntries
	}
	return &LogRing{max: max, entries: make([]protocol.LogEntry, 0, max)}
}

func (l *LogRing) Record(e protocol.LogEntry) {
	if e.Timestamp == 0 {
		e.Timestamp = time.Now().UnixMilli()
	}
	if e.Product == "" {
		e.Product = protocol.ChannelFromPath(e.Path)
	}
	e.Error = safeDiagnostic(e.Error, e.Status)
	e.UsageKnown = e.UsageKnown || e.PromptTokens > 0 || e.OutputTokens > 0
	if l.usage != nil {
		select {
		case l.usage.queue <- e:
		case <-l.usage.stop:
		default:
			// Bound backpressure so a broken disk cannot stall the proxy indefinitely.
			select {
			case l.usage.queue <- e:
			case <-l.usage.stop:
			case <-time.After(250 * time.Millisecond):
				l.usage.dropped.Add(1)
				log.Print("usage backlog full")
			}
		}
	}
	l.TotalRequests.Add(1)
	if e.Status >= 200 && e.Status < 300 {
		l.SuccessRequests.Add(1)
	}
	l.TotalPromptTok.Add(int64(e.PromptTokens))
	l.TotalOutputTok.Add(int64(e.OutputTokens))

	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.entries) >= l.max {
		copy(l.entries, l.entries[1:])
		l.entries[len(l.entries)-1] = e
	} else {
		l.entries = append(l.entries, e)
	}
}

func (l *LogRing) Snapshot() []protocol.LogEntry {
	l.mu.RLock()
	defer l.mu.RUnlock()
	n := len(l.entries)
	out := make([]protocol.LogEntry, n)
	for i := 0; i < n; i++ {
		out[i] = l.entries[n-1-i]
	}
	return out
}

func (l *LogRing) Clear() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.entries = l.entries[:0]
}

// ProxyServer manages the lifecycle of the public 127.0.0.1 HTTP API gateway.
type ProxyServer struct {
	Router    *router.Router
	Logs      *LogRing
	StartedAt time.Time

	mu        sync.Mutex
	srv       *http.Server
	ln        net.Listener
	running   bool
	listenErr string
	addr      string
}

func NewProxyServer(r *router.Router, logs *LogRing) *ProxyServer {
	return &ProxyServer{
		Router:    r,
		Logs:      logs,
		StartedAt: time.Now(),
	}
}

// registerChannelRoutes attaches a full protocol family under a channel prefix.
func registerChannelRoutes(mux *http.ServeMux, prefix string, h *protocol.Handler) {
	mux.HandleFunc("GET "+prefix+"/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "service": "buddy-gateway", "channel": strings.TrimPrefix(prefix, "/")})
	})
	mux.HandleFunc("GET "+prefix+"/v1/models", h.HandleModels)
	mux.HandleFunc("POST "+prefix+"/v1/chat/completions", h.HandleOpenAIChat)
	mux.HandleFunc("POST "+prefix+"/v1/responses", h.HandleOpenAIResponses)
	mux.HandleFunc("POST "+prefix+"/v1/messages", h.HandleAnthropicMessages)
	mux.HandleFunc("POST "+prefix+"/v1/messages/count_tokens", h.HandleAnthropicCountTokens)
	mux.HandleFunc("POST "+prefix+"/v1/images/generations", h.HandleImageGenerations)
	mux.HandleFunc("POST "+prefix+"/v1/images/edits", h.HandleImageEdits)
	mux.HandleFunc("POST "+prefix+"/v1/search", h.HandleSearch)
	mux.HandleFunc("POST "+prefix+"/v1/webfetch", h.HandleWebFetch)
	mux.HandleFunc("POST "+prefix+"/v1/agentic_search", h.HandleAgenticSearch)
}

func (p *ProxyServer) BuildHandler() http.Handler {
	h := &protocol.Handler{
		Router: p.Router,
		Logs:   p.Logs,
	}
	mux := http.NewServeMux()

	// Independent channel APIs (unified /v1 retired for external clients).
	registerChannelRoutes(mux, "/workbuddy", h)
	registerChannelRoutes(mux, "/workbuddy-ai", h)
	registerChannelRoutes(mux, "/qwenwork", h)
	registerChannelRoutes(mux, "/qwenwork-intl", h)

	// Root health (no auth) for quick liveness checks.
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":  "ok",
			"service": "buddy-gateway",
			"channels": []string{
				"GET http://" + p.addrForResponse() + "/workbuddy/health",
				"GET http://" + p.addrForResponse() + "/workbuddy-ai/health",
				"GET http://" + p.addrForResponse() + "/qwenwork/health",
				"GET http://" + p.addrForResponse() + "/qwenwork-intl/health",
			},
		})
	})

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if origin := r.Header.Get("Origin"); origin != "" && isLocalOrigin(origin) {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Vary", "Origin")
			w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, x-api-key, anthropic-version, anthropic-beta, X-Product-Channel, X-Conversation-ID")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}

		// Clients disagree about whether the configured base URL already ends
		// with /v1 (CC Switch appends "/v1/messages", the Anthropic SDK appends
		// "/v1/messages" too, some tools append only "/messages"). Accept all of
		// them: collapse a duplicated /v1 and insert a missing one.
		if np := normalizeChannelPath(r.URL.Path); np != r.URL.Path {
			r.URL.Path = np
		}

		// Only the two channel prefixes are exposed; everything else is 404.
		ch := protocol.ChannelFromPath(r.URL.Path)
		if ch == "" && r.URL.Path != "/health" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]any{
					"message": "unified /v1 has been retired; use /workbuddy/v1, /workbuddy-ai/v1, /qwenwork/v1, or /qwenwork-intl/v1",
					"type":    "not_found",
				},
			})
			return
		}

		if ch != "" {
			cfg := p.Router.Store.Config()
			if cfg.RequireAPIKey {
				expected := cfg.KeyForProduct(ch)
				if !checkAPIKey(r, expected) {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusUnauthorized)
					if strings.Contains(r.URL.Path, "/v1/messages") {
						_ = json.NewEncoder(w).Encode(map[string]any{
							"type":  "error",
							"error": map[string]any{"type": "authentication_error", "message": "invalid API key for " + ch + " channel"},
						})
					} else {
						_ = json.NewEncoder(w).Encode(map[string]any{
							"error": map[string]any{"type": "authentication_error", "message": "invalid API key for " + ch + " channel"},
						})
					}
					return
				}
			}
		}

		mux.ServeHTTP(w, r)
	})
}

// normalizeChannelPath makes the channel prefixes tolerant of the common
// variants clients send:
//
//	/workbuddy/models            -> /workbuddy/v1/models
//	/workbuddy/v1/v1/messages    -> /workbuddy/v1/messages
//	/workbuddy/messages          -> /workbuddy/v1/messages
//
// Paths outside the channel prefixes are returned unchanged.
func normalizeChannelPath(p string) string {
	for _, prefix := range []string{"/workbuddy-ai", "/workbuddy", "/qwenwork-intl", "/qwenwork"} {
		if p == prefix || p == prefix+"/" {
			return prefix + "/health"
		}
		if !strings.HasPrefix(p, prefix+"/") {
			continue
		}
		rest := strings.TrimPrefix(p, prefix+"/")
		for strings.HasPrefix(rest, "v1/v1/") {
			rest = strings.TrimPrefix(rest, "v1/")
		}
		if rest == "v1/v1" {
			rest = "v1"
		}
		if rest != "health" && rest != "v1" && !strings.HasPrefix(rest, "v1/") {
			rest = "v1/" + rest
		}
		return prefix + "/" + rest
	}
	return p
}

func (p *ProxyServer) addrForResponse() string {
	cfg := p.Router.Store.Config()
	return fmt.Sprintf("%s:%d", cfg.Host, cfg.Port)
}

func (p *ProxyServer) Start() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.running {
		return nil
	}
	cfg := p.Router.Store.Config()
	addr := fmt.Sprintf("%s:%d", cfg.Host, cfg.Port)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		p.listenErr = err.Error()
		return err
	}
	p.serveLocked(ln, addr)
	return nil
}

// Bind first. A failed bind or config write leaves the original listener intact.
func (p *ProxyServer) configure(port *int, update func(*config.Config)) (config.Config, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	prev := p.Router.Store.Config()
	var ln net.Listener
	if port != nil && *port != prev.Port {
		if *port < 1 || *port > 65535 {
			return prev, fmt.Errorf("invalid port")
		}
		var err error
		ln, err = net.Listen("tcp", fmt.Sprintf("%s:%d", prev.Host, *port))
		if err != nil {
			return prev, err
		}
	}
	cfg, err := p.Router.Store.UpdateConfig(update)
	if ln != nil {
		if err != nil || !p.running {
			ln.Close()
		} else {
			old := p.srv
			p.serveLocked(ln, ln.Addr().String())
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				_ = old.Shutdown(ctx)
			}()
		}
	}
	return cfg, err
}
func (p *ProxyServer) serveLocked(ln net.Listener, addr string) {
	srv := &http.Server{
		Handler:           p.BuildHandler(),
		ReadHeaderTimeout: 30 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	p.ln = ln
	p.srv = srv
	p.running = true
	p.listenErr = ""
	p.addr = addr

	go func() {
		err := srv.Serve(ln)
		p.mu.Lock()
		if p.srv == srv {
			p.running = false
			if err != nil && err != http.ErrServerClosed {
				p.listenErr = err.Error()
			}
		}
		p.mu.Unlock()
	}()
}

func (p *ProxyServer) Stop(ctx context.Context) error {
	p.mu.Lock()
	srv := p.srv
	p.srv = nil
	p.ln = nil
	p.running = false
	p.mu.Unlock()
	if srv == nil {
		return nil
	}
	return srv.Shutdown(ctx)
}

func (p *ProxyServer) Restart(ctx context.Context) error {
	_ = p.Stop(ctx)
	return p.Start()
}

func (p *ProxyServer) State() (running bool, addr string, lastErr string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.running, p.addr, p.listenErr
}

func isLocalOrigin(origin string) bool {
	u, err := url.Parse(strings.TrimSpace(origin))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

func checkAPIKey(r *http.Request, expected string) bool {
	var provided string
	if authz := strings.TrimSpace(r.Header.Get("Authorization")); authz != "" {
		if rest, ok := strings.CutPrefix(authz, "Bearer "); ok {
			provided = strings.TrimSpace(rest)
		} else if rest, ok := strings.CutPrefix(authz, "bearer "); ok {
			provided = strings.TrimSpace(rest)
		}
	}
	if provided == "" {
		provided = strings.TrimSpace(r.Header.Get("x-api-key"))
	}
	if provided == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(provided), []byte(expected)) == 1
}
