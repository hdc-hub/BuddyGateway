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

// ExecuteChatWithSearch runs upstream.Chat, handling up to 3 automatic rounds when the
// client requested built-in web search and the model invokes builtinWebSearchToolName.
func (h *Handler) ExecuteChatWithSearch(
	ctx context.Context,
	req upstream.ChatRequest,
	enableBuiltinSearch bool,
	onEvent func(upstream.StreamEvent),
) (upstream.ChatResult, error) {
	if !enableBuiltinSearch {
		return h.callWithCooldown(ctx, req, onEvent)
	}

	// Inject the official web_search function tool alongside any caller tools.
	curReq := req
	curReq.Tools = append([]any{builtinWebSearchToolDef}, req.Tools...)

	const maxSearchRounds = 3
	for round := 0; round < maxSearchRounds; round++ {
		// Buffer events while checking if the model wants to run web search.
		// If the model starts emitting normal text without calling search, forward immediately on the final round or buffer cleanly.
		var buffered []upstream.StreamEvent
		res, err := h.callWithCooldown(ctx, curReq, func(ev upstream.StreamEvent) {
			buffered = append(buffered, ev)
		})
		if err != nil {
			return res, err
		}

		// Check if any tool call is our internal web search tool.
		var searchCalls []upstream.ToolCall
		for _, tc := range res.ToolCalls {
			if tc.Name == builtinWebSearchToolName {
				searchCalls = append(searchCalls, tc)
			}
		}
		if len(searchCalls) == 0 {
			// No internal search calls -> replay buffered events to caller and return.
			if onEvent != nil {
				for _, ev := range buffered {
					onEvent(ev)
				}
			}
			return res, nil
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

	// Final round without the search tool to force a direct answer, streaming straight to caller.
	curReq.Tools = req.Tools
	return h.callWithCooldown(ctx, curReq, onEvent)
}

func (h *Handler) callWithCooldown(ctx context.Context, req upstream.ChatRequest, onEvent func(upstream.StreamEvent)) (upstream.ChatResult, error) {
	res, err := h.Router.ChatWithAuthRetry(ctx, req, onEvent)
	if err != nil {
		var ue *upstream.UpstreamError
		if errors.As(err, &ue) && (ue.Status == http.StatusTooManyRequests || ue.Code == 6004) {
			h.Router.MarkCooldown(req.Account.ID, req.Model, 2*time.Minute)
		}
	}
	return res, err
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
