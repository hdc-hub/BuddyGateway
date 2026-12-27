package protocol

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"buddy-gateway/internal/config"
	"buddy-gateway/internal/upstream"
)

// HandleModels serves GET /{channel}/v1/models (or legacy GET /v1/models).
// Channel-prefixed responses contain ONLY that channel's usable models.
func (h *Handler) HandleModels(w http.ResponseWriter, r *http.Request) {
	ch := ChannelFromPath(r.URL.Path)
	now := time.Now().Unix()
	data := []map[string]any{}

	if ch != "" {
		grouped := h.Router.ChannelModelsFor(ch)
		onlyAvailable := r.URL.Query().Get("only_available") != "0"
		list := append(append([]config.ModelView{}, grouped.Chat...), grouped.Media...)
		if !onlyAvailable {
			list = append(list, grouped.Unavailable...)
		}
		for _, m := range list {
			data = append(data, modelViewToOpenAI(m, ch, now))
		}
	} else {
		// Legacy unified entry (kept for internal/admin compatibility).
		merged := h.Router.MergedModels(strings.TrimSpace(r.URL.Query().Get("product")))
		for _, m := range merged {
			item := map[string]any{
				"id":                 m.ID,
				"object":             "model",
				"created":            now,
				"owned_by":           m.SelectedProduct,
				"name":               m.Name,
				"product":            m.SelectedProduct,
				"available_products": m.AvailableProducts,
				"category":           m.Category,
				"supports_images":    m.SupportsImages,
				"supports_tools":     m.SupportsTools,
				"supports_reasoning": m.SupportsReasoning,
			}
			if m.MaxInputTokens > 0 {
				item["context_length"] = m.MaxInputTokens
				item["max_input_tokens"] = m.MaxInputTokens
			}
			if m.MaxOutputTokens > 0 {
				item["max_output_tokens"] = m.MaxOutputTokens
			}
			if c, ok := m.CreditsByProduct[m.SelectedProduct]; ok {
				item["credits"] = c
			}
			data = append(data, item)
		}
	}
	if data == nil {
		data = []map[string]any{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"object": "list",
		"data":   data,
	})
}

func modelViewToOpenAI(m config.ModelView, ch string, now int64) map[string]any {
	item := map[string]any{
		"id":                 m.ID,
		"object":             "model",
		"created":            now,
		"owned_by":           ch,
		"name":               m.Name,
		"product":            ch,
		"category":           m.Category,
		"status":             m.Status,
		"status_text":        m.StatusText,
		"supports_images":    m.SupportsImages,
		"supports_tools":     m.SupportsTools,
		"supports_reasoning": m.SupportsReasoning,
		"available_products": []string{ch},
	}
	if m.Credits != "" {
		item["credits"] = m.Credits
	}
	if m.MaxInputTokens > 0 {
		item["context_length"] = m.MaxInputTokens
		item["max_input_tokens"] = m.MaxInputTokens
	}
	if m.MaxOutputTokens > 0 {
		item["max_output_tokens"] = m.MaxOutputTokens
	}
	return item
}

// HandleOpenAIChat serves POST /{channel}/v1/chat/completions (and legacy /v1/chat/completions).
func (h *Handler) HandleOpenAIChat(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	raw, err := readBodyLimited(r, 64<<20)
	if err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "failed to read request body")
		return
	}

	var req struct {
		Model               string           `json:"model"`
		Messages            []map[string]any `json:"messages"`
		Stream              bool             `json:"stream"`
		Tools               []any            `json:"tools"`
		ToolChoice          any              `json:"tool_choice"`
		Temperature         *float64         `json:"temperature"`
		TopP                *float64         `json:"top_p"`
		MaxTokens           int              `json:"max_tokens"`
		MaxCompletionTokens int              `json:"max_completion_tokens"`
		ReasoningEffort     string           `json:"reasoning_effort"`
		Reasoning           map[string]any   `json:"reasoning"`
		Stop                any              `json:"stop"`
		WebSearchOptions    map[string]any   `json:"web_search_options"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid JSON: "+err.Error())
		return
	}
	if len(req.Messages) == 0 {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "messages must not be empty")
		return
	}

	maxTok := req.MaxCompletionTokens
	if maxTok <= 0 {
		maxTok = req.MaxTokens
	}

	enableSearch := req.WebSearchOptions != nil
	var filteredTools []any
	for _, t := range req.Tools {
		if tm, ok := t.(map[string]any); ok {
			tt := strings.ToLower(fmt.Sprint(tm["type"]))
			if strings.HasPrefix(tt, "web_search") {
				enableSearch = true
				continue
			}
		}
		filteredTools = append(filteredTools, t)
	}

	if enableSearch && rejectQwenMediaSearch(w, r, "web search") {
		return
	}
	sel, err := h.channelSelect(r.Context(), r, req.Model, false)
	if err != nil {
		st, code, _ := channelSelectFailure(err)
		recordLog(h.Logs, LogEntry{
			Protocol: "openai-chat", Method: r.Method, Path: r.URL.Path,
			Model: req.Model, Status: st,
			Stream: req.Stream, LatencyMs: time.Since(started).Milliseconds(), Error: err.Error(),
		})
		writeOpenAIError(w, st, code, err.Error())
		return
	}

	cfg := h.Router.Store.Config()
	upReq := upstream.ChatRequest{
		Account:         sel.Account,
		Model:           sel.UpstreamModel,
		ConversationID:  strings.TrimSpace(r.Header.Get("X-Conversation-ID")),
		Messages:        req.Messages,
		Tools:           filteredTools,
		ToolChoice:      req.ToolChoice,
		Temperature:     req.Temperature,
		TopP:            req.TopP,
		MaxTokens:       maxTok,
		ReasoningEffort: req.ReasoningEffort,
		Reasoning:       req.Reasoning,
		DefaultEffort:   h.Router.DefaultEffort(sel.Account.ID, sel.UpstreamModel),
		Stop:            req.Stop,
		Desensitize:     cfg.Desensitize,
	}

	responseModel := req.Model
	if responseModel == "" {
		responseModel = sel.UpstreamModel
	}

	if !req.Stream {
		res, err := h.ExecuteChatWithSearch(r.Context(), &upReq, enableSearch, nil)
		if err != nil {
			st := httpStatusFromError(err)
			recordLog(h.Logs, LogEntry{
				Protocol: "openai-chat", Method: r.Method, Path: r.URL.Path,
				Model: responseModel, Product: sel.Product, AccountLabel: upReq.Account.Label, AccountID: upReq.Account.ID, DispatchTrace: *upReq.Trace, ErrorKind: errorKind(err),
				FirstTokenMs: res.FirstTokenMs, PromptTokens: res.Usage.PromptTokens, OutputTokens: res.Usage.CompletionTokens, CachedTokens: res.Usage.CachedTokens, UsageKnown: res.Usage.Reported,
				Status: st, Stream: false, LatencyMs: time.Since(started).Milliseconds(), Error: err.Error(),
			})
			writeOpenAIError(w, st, "upstream_error", err.Error())
			return
		}
		msg := map[string]any{
			"role":    "assistant",
			"content": res.Content,
		}
		if res.Reasoning != "" {
			msg["reasoning_content"] = res.Reasoning
		}
		if len(res.ToolCalls) > 0 {
			tcs := make([]map[string]any, 0, len(res.ToolCalls))
			for _, tc := range res.ToolCalls {
				tcs = append(tcs, map[string]any{
					"id":   tc.ID,
					"type": "function",
					"function": map[string]any{
						"name":      tc.Name,
						"arguments": tc.Arguments,
					},
				})
			}
			msg["tool_calls"] = tcs
			if res.Content == "" {
				msg["content"] = nil
			}
		}
		recordLog(h.Logs, LogEntry{
			Protocol: "openai-chat", Method: r.Method, Path: r.URL.Path,
			Model: responseModel, Product: sel.Product, AccountLabel: upReq.Account.Label, AccountID: upReq.Account.ID, DispatchTrace: *upReq.Trace, ErrorKind: errorKind(err),
			Status: http.StatusOK, Stream: false,
			FirstTokenMs: res.FirstTokenMs, LatencyMs: time.Since(started).Milliseconds(),
			PromptTokens: res.Usage.PromptTokens, OutputTokens: res.Usage.CompletionTokens, CachedTokens: res.Usage.CachedTokens, UsageKnown: res.Usage.Reported,
		})
		writeJSON(w, http.StatusOK, map[string]any{
			"id":      res.ID,
			"object":  "chat.completion",
			"created": time.Now().Unix(),
			"model":   responseModel,
			"choices": []map[string]any{{
				"index":         0,
				"message":       msg,
				"finish_reason": res.FinishReason,
			}},
			"usage": openAIUsageMap(res.Usage),
		})
		return
	}

	cmplID := "chatcmpl-" + config.RandomHex(12)
	created := time.Now().Unix()
	var flusher http.Flusher
	headersSent := false
	sentRole := false

	ensureStream := func() {
		if !headersSent {
			flusher = setupSSEHeaders(w)
			headersSent = true
		}
		if !sentRole {
			sentRole = true
			writeSSEData(w, flusher, map[string]any{
				"id": cmplID, "object": "chat.completion.chunk", "created": created, "model": responseModel,
				"choices": []map[string]any{{
					"index": 0, "delta": map[string]any{"role": "assistant"}, "finish_reason": nil,
				}},
			})
		}
	}

	res, err := h.ExecuteChatWithSearch(r.Context(), &upReq, enableSearch, func(ev upstream.StreamEvent) {
		switch ev.Type {
		case "thinking":
			ensureStream()
			writeSSEData(w, flusher, map[string]any{
				"id": cmplID, "object": "chat.completion.chunk", "created": created, "model": responseModel,
				"choices": []map[string]any{{
					"index": 0, "delta": map[string]any{"reasoning_content": ev.Thinking}, "finish_reason": nil,
				}},
			})
		case "text":
			ensureStream()
			writeSSEData(w, flusher, map[string]any{
				"id": cmplID, "object": "chat.completion.chunk", "created": created, "model": responseModel,
				"choices": []map[string]any{{
					"index": 0, "delta": map[string]any{"content": ev.Text}, "finish_reason": nil,
				}},
			})
		case "tool_delta":
			ensureStream()
			fn := map[string]any{}
			if ev.ToolName != "" {
				fn["name"] = ev.ToolName
			}
			if ev.ToolArgsDelta != "" {
				fn["arguments"] = ev.ToolArgsDelta
			}
			tcDelta := map[string]any{
				"index":    ev.ToolIndex,
				"type":     "function",
				"function": fn,
			}
			if ev.ToolName != "" {
				tcDelta["id"] = ev.ToolID
			}
			writeSSEData(w, flusher, map[string]any{
				"id": cmplID, "object": "chat.completion.chunk", "created": created, "model": responseModel,
				"choices": []map[string]any{{
					"index": 0, "delta": map[string]any{"tool_calls": []any{tcDelta}}, "finish_reason": nil,
				}},
			})
		case "finish":
			ensureStream()
			writeSSEData(w, flusher, map[string]any{
				"id": cmplID, "object": "chat.completion.chunk", "created": created, "model": responseModel,
				"choices": []map[string]any{{
					"index": 0, "delta": map[string]any{}, "finish_reason": ev.FinishReason,
				}},
			})
			if ev.Usage != nil && (ev.Usage.PromptTokens > 0 || ev.Usage.CompletionTokens > 0) {
				writeSSEData(w, flusher, map[string]any{
					"id": cmplID, "object": "chat.completion.chunk", "created": created, "model": responseModel,
					"choices": []any{},
					"usage":   openAIUsageMap(*ev.Usage),
				})
			}
		}
	})

	if err != nil {
		st := httpStatusFromError(err)
		recordLog(h.Logs, LogEntry{
			Protocol: "openai-chat", Method: r.Method, Path: r.URL.Path,
			Model: responseModel, Product: sel.Product, AccountLabel: upReq.Account.Label, AccountID: upReq.Account.ID, DispatchTrace: *upReq.Trace, ErrorKind: errorKind(err),
			FirstTokenMs: res.FirstTokenMs, PromptTokens: res.Usage.PromptTokens, OutputTokens: res.Usage.CompletionTokens, CachedTokens: res.Usage.CachedTokens, UsageKnown: res.Usage.Reported,
			Status: st, Stream: true, LatencyMs: time.Since(started).Milliseconds(), Error: err.Error(),
		})
		if !headersSent {
			writeOpenAIError(w, st, "upstream_error", err.Error())
		} else {
			writeSSEData(w, flusher, map[string]any{"error": map[string]any{"message": err.Error(), "type": "upstream_error"}})
			_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
			if flusher != nil {
				flusher.Flush()
			}
		}
		return
	}

	if !headersSent {
		ensureStream()
	}
	_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	if flusher != nil {
		flusher.Flush()
	}
	recordLog(h.Logs, LogEntry{
		Protocol: "openai-chat", Method: r.Method, Path: r.URL.Path,
		Model: responseModel, Product: sel.Product, AccountLabel: upReq.Account.Label, AccountID: upReq.Account.ID, DispatchTrace: *upReq.Trace, ErrorKind: errorKind(err),
		Status: http.StatusOK, Stream: true,
		FirstTokenMs: res.FirstTokenMs, LatencyMs: time.Since(started).Milliseconds(),
		PromptTokens: res.Usage.PromptTokens, OutputTokens: res.Usage.CompletionTokens, CachedTokens: res.Usage.CachedTokens, UsageKnown: res.Usage.Reported,
	})
}

func openAIUsageMap(u upstream.Usage) map[string]any {
	m := map[string]any{
		"prompt_tokens":     u.PromptTokens,
		"completion_tokens": u.CompletionTokens,
		"total_tokens":      u.TotalTokens,
	}
	if u.CachedTokens > 0 {
		m["prompt_tokens_details"] = map[string]any{"cached_tokens": u.CachedTokens}
	}
	if u.ReasoningTokens > 0 {
		m["completion_tokens_details"] = map[string]any{"reasoning_tokens": u.ReasoningTokens}
	}
	return m
}
