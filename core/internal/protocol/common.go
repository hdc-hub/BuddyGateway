package protocol

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"buddy-gateway/internal/config"
	"buddy-gateway/internal/router"
	"buddy-gateway/internal/upstream"
)

// LogEntry records one handled API request in the in-memory ring buffer.
type LogEntry struct {
	upstream.DispatchTrace
	ErrorKind    string `json:"errorKind,omitempty"`
	UsageKnown   bool   `json:"usageKnown"`
	ID           string `json:"id"`
	Timestamp    int64  `json:"timestamp"`
	Protocol     string `json:"protocol"` // "openai-chat" | "openai-responses" | "anthropic" | "images" | "search" | "webfetch"
	Method       string `json:"method"`
	Path         string `json:"path"`
	Model        string `json:"model"`
	Product      string `json:"product"`
	AccountLabel string `json:"accountLabel"`
	AccountID    string `json:"accountId"`
	Status       int    `json:"status"`
	Stream       bool   `json:"stream"`
	FirstTokenMs int64  `json:"firstTokenMs,omitempty"`
	LatencyMs    int64  `json:"latencyMs"`
	PromptTokens int    `json:"promptTokens,omitempty"`
	OutputTokens int    `json:"outputTokens,omitempty"`
	CachedTokens int    `json:"cachedTokens,omitempty"`
	Error        string `json:"error,omitempty"`
}

type LogRecorder interface {
	Record(entry LogEntry)
}

type Handler struct {
	Router *router.Router
	Logs   LogRecorder
}

// ChannelFromPath extracts the forced channel from the URL path prefix.
// Returns "" when the legacy unified /v1 path is used (kept for admin compat).
func ChannelFromPath(path string) string {
	switch {
	case strings.HasPrefix(path, "/workbuddy/v1") || path == "/workbuddy/health":
		return config.ProductWorkBuddy
	case strings.HasPrefix(path, "/workbuddy-ai/v1") || path == "/workbuddy-ai/health":
		return config.ProductCodeBuddy
	case strings.HasPrefix(path, "/qwenwork-intl/v1") || path == "/qwenwork-intl/health":
		return config.ProductQwenWorkIntl
	case strings.HasPrefix(path, "/qwenwork/v1") || path == "/qwenwork/health":
		return config.ProductQwenWork
	default:
		return ""
	}
}

// channelSelect picks the account using channel-locked routing when a channel
// prefix is present, otherwise falling back to the merged router.
func (h *Handler) channelSelect(ctx context.Context, r *http.Request, model string, allowMedia bool) (router.RouteSelection, error) {
	if ch := ChannelFromPath(r.URL.Path); ch != "" {
		return h.Router.SelectChannelAccount(ctx, ch, model, allowMedia)
	}
	return h.Router.SelectAccount(ctx, model, strings.TrimSpace(r.Header.Get("X-Product-Channel")))
}

// channelSelectFailure classifies a channel selection error. A model that is
// absent from (or excluded on) the requested channel is a hard 404 — channel
// isolation never falls back — while everything else is a transient 503.
func channelSelectFailure(err error) (status int, code, anthropicType string) {
	if strings.Contains(err.Error(), "not available on") {
		return http.StatusNotFound, "model_not_found", "not_found_error"
	}
	return http.StatusServiceUnavailable, "service_unavailable", "overloaded_error"
}

const builtinWebSearchToolName = "__buddy_web_search__"

var builtinWebSearchToolDef = map[string]any{
	"type": "function",
	"function": map[string]any{
		"name":        builtinWebSearchToolName,
		"description": "Search the web for up-to-date information using the official search engine.",
		"parameters": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"query": map[string]any{
					"type":        "string",
					"description": "The search query string.",
				},
				"max_results": map[string]any{
					"type":        "integer",
					"description": "Maximum number of results to return (default 5).",
				},
			},
			"required": []string{"query"},
		},
	},
}

// ExecuteChatWithSearch updates req.Account when a different account actually
// handled this request. Keep all later search rounds on that same account.
func (h *Handler) ExecuteChatWithSearch(ctx context.Context, req *upstream.ChatRequest, search bool, onEvent func(upstream.StreamEvent)) (upstream.ChatResult, error) {
	req.Trace = &upstream.DispatchTrace{Initial: req.Account.ID}
	if search && !config.SupportsSearch(req.Account.Product) {
		return upstream.ChatResult{}, &upstream.UpstreamError{Status: 400, Message: "unsupported_feature: web search"}
	}
	if !search {
		return h.callWithCooldown(ctx, req, true, onEvent)
	}
	started := time.Now()
	curReq := *req
	curReq.Tools = append([]any{builtinWebSearchToolDef}, req.Tools...)
	const maxSearchRounds = 3
	var usage upstream.Usage
	var first time.Time
	var text, thinking strings.Builder
	for round := 0; ; round++ {
		if round == maxSearchRounds {
			curReq.Tools = req.Tools
		}
		// Forward prose immediately. Only tool calls need classification; usage
		// and finish are emitted once, when the last round has completed.
		forward := func(ev upstream.StreamEvent) {
			if ev.Type != "text" && ev.Type != "thinking" {
				return
			}
			if first.IsZero() {
				first = time.Now()
			}
			if onEvent != nil {
				onEvent(ev)
			}
		}
		res, err := h.callWithCooldown(ctx, &curReq, round == 0, forward)
		req.Account = curReq.Account
		usage.Reported = usage.Reported || res.Usage.Reported
		usage.PromptTokens += res.Usage.PromptTokens
		usage.CompletionTokens += res.Usage.CompletionTokens
		usage.TotalTokens += res.Usage.TotalTokens
		usage.ReasoningTokens += res.Usage.ReasoningTokens
		usage.CachedTokens += res.Usage.CachedTokens
		res.Usage = usage
		if err != nil || round == maxSearchRounds {
			if !first.IsZero() {
				res.FirstTokenMs = first.Sub(started).Milliseconds()
			}
			if err != nil {
				return res, err
			}
		}
		text.WriteString(res.Content)
		thinking.WriteString(res.Reasoning)
		var searchCalls, external []upstream.ToolCall
		for _, tc := range res.ToolCalls {
			if tc.Name == builtinWebSearchToolName {
				searchCalls = append(searchCalls, tc)
			} else {
				external = append(external, tc)
			}
		}
		// A caller tool requires the client's reply. Return it to the caller
		// instead of swallowing it or leaking an internal tool into their history.
		if len(searchCalls) == 0 || len(external) > 0 {
			res.Content, res.Reasoning = text.String(), thinking.String()
			res.ToolCalls = external
			res.Usage = usage
			if first.IsZero() && len(external) > 0 {
				first = time.Now()
			}
			if !first.IsZero() {
				res.FirstTokenMs = first.Sub(started).Milliseconds()
			}
			if onEvent != nil {
				for i, tc := range external {
					onEvent(upstream.StreamEvent{Type: "tool_delta", ToolIndex: i, ToolID: tc.ID, ToolName: tc.Name, ToolArgsDelta: tc.Arguments})
				}
				onEvent(upstream.StreamEvent{Type: "finish", FinishReason: res.FinishReason, Usage: &res.Usage})
			}
			return res, nil
		}
		if round == maxSearchRounds {
			return res, errors.New("upstream exceeded web search round limit")
		}
		if acc, ok := h.Router.Store.GetAccount(curReq.Account.ID); ok {
			curReq.Account = acc
		}
		// Append assistant tool_calls message + executed search results, then loop.
		assistantToolCalls := make([]any, 0, len(searchCalls))
		for _, tc := range searchCalls {
			assistantToolCalls = append(assistantToolCalls, map[string]any{
				"id":   tc.ID,
				"type": "function",
				"function": map[string]any{
					"name":      tc.Name,
					"arguments": tc.Arguments,
				},
			})
		}
		assistantMsg := map[string]any{
			"role":       "assistant",
			"content":    res.Content,
			"tool_calls": assistantToolCalls,
		}
		if res.Reasoning != "" {
			assistantMsg["reasoning_content"] = res.Reasoning
		}
		curReq.Messages = append(curReq.Messages, assistantMsg)

		for _, tc := range searchCalls {
			var args struct {
				Query      string `json:"query"`
				MaxResults int    `json:"max_results"`
			}
			_ = json.Unmarshal([]byte(tc.Arguments), &args)
			searchRes, sErr := h.Router.Upstream.WebSearch(ctx, upstream.WebSearchRequest{
				Account:    curReq.Account,
				Query:      args.Query,
				MaxResults: args.MaxResults,
			})
			var content string
			if sErr != nil {
				content = fmt.Sprintf(`{"error": %q}`, sErr.Error())
			} else {
				raw, _ := json.Marshal(searchRes)
				content = string(raw)
			}
			curReq.Messages = append(curReq.Messages, map[string]any{
				"role":         "tool",
				"tool_call_id": tc.ID,
				"name":         tc.Name,
				"content":      content,
			})
		}

	}
}

// Retry only explicit upstream rejections before the first content or tool
// delta. A transport failure may already have incurred a charge.
func (h *Handler) callWithCooldown(ctx context.Context, req *upstream.ChatRequest, allowAlternate bool, onEvent func(upstream.StreamEvent)) (upstream.ChatResult, error) {
	req.Trace.Rounds++
	for {
		res, err := h.Router.ChatWithAuthRetry(ctx, *req, onEvent)
		var ue *upstream.UpstreamError
		if err == nil || ctx.Err() != nil || !errors.As(err, &ue) {
			return res, err
		}
		limited := ue.Status == http.StatusTooManyRequests || ue.Code == 6004
		exhausted := ue.Status == http.StatusPaymentRequired || ue.Code == 14018
		if exhausted {
			h.Router.AdvanceQuota(req.Account)
		}
		if limited || exhausted {
			h.Router.MarkCooldown(req.Account.ID, req.Model, 2*time.Minute)
		}
		if !allowAlternate || res.Started || !(limited || exhausted || ue.Status == http.StatusUnauthorized || ue.Status == http.StatusServiceUnavailable || ue.Code == 11158) {
			return res, err
		}
		alt, altErr := h.Router.AlternateAccount(ctx, req.Account, req.Model)
		if altErr != nil || ctx.Err() != nil {
			return res, err
		}
		req.Trace.SwitchReason = errorKind(ue)
		req.Account = alt.Account
		req.DefaultEffort = h.Router.DefaultEffort(alt.Account.ID, req.Model)
		allowAlternate = false
	}
}

func readBodyLimited(r *http.Request, limitBytes int64) ([]byte, error) {
	defer r.Body.Close()
	return io.ReadAll(io.LimitReader(r.Body, limitBytes))
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeOpenAIError(w http.ResponseWriter, status int, errType, msg string) {
	writeJSON(w, status, map[string]any{
		"error": map[string]any{
			"message": msg,
			"type":    errType,
			"code":    status,
		},
	})
}

func writeAnthropicError(w http.ResponseWriter, status int, errType, msg string) {
	writeJSON(w, status, map[string]any{
		"type": "error",
		"error": map[string]any{
			"type":    errType,
			"message": msg,
		},
	})
}

func writeSSEData(w http.ResponseWriter, flusher http.Flusher, payload any) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(w, "data: %s\n\n", raw)
	if flusher != nil {
		flusher.Flush()
	}
}

func writeSSENamed(w http.ResponseWriter, flusher http.Flusher, event string, payload any) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, raw)
	if flusher != nil {
		flusher.Flush()
	}
}

func setupSSEHeaders(w http.ResponseWriter) http.Flusher {
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	f, _ := w.(http.Flusher)
	if f != nil {
		f.Flush()
	}
	return f
}

func httpStatusFromError(err error) int {
	if upstream.IsClientCanceled(err) {
		return 499 // client closed request (Claude Code timeout / user cancel)
	}
	var ue *upstream.UpstreamError
	if errors.As(err, &ue) && ue.Status >= 400 && ue.Status < 600 {
		return ue.Status
	}
	if strings.Contains(strings.ToLower(err.Error()), "no active") {
		return http.StatusServiceUnavailable
	}
	return http.StatusBadGateway
}

func recordLog(rec LogRecorder, entry LogEntry) {
	if rec == nil {
		return
	}
	if entry.ID == "" {
		entry.ID = "req_" + config.RandomHex(6)
	}
	if entry.Timestamp == 0 {
		entry.Timestamp = time.Now().UnixMilli()
	}
	rec.Record(entry)
}

func errorKind(err error) string {
	if err == nil {
		return ""
	}
	var ue *upstream.UpstreamError
	if errors.As(err, &ue) {
		switch {
		case ue.Code == 6004 || ue.Status == 429:
			return "limited"
		case ue.Code == 14018 || ue.Status == 402:
			return "quota"
		case ue.Status == 401:
			return "auth"
		case ue.Status == 403 || ue.Code == 11158:
			return "permission"
		case ue.Status == 503:
			return "busy"
		case ue.Status >= 500:
			return "upstream"
		default:
			return "request"
		}
	}
	if errors.Is(err, upstream.ErrIncompleteStream) {
		return "incomplete"
	}
	if errors.Is(err, upstream.ErrStreamIdle) || errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	if upstream.IsClientCanceled(err) {
		return "canceled"
	}
	return "network"
}
