package protocol

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"buddy-gateway/internal/config"
	"buddy-gateway/internal/upstream"
)

// HandleAnthropicMessages serves POST /v1/messages (Claude Code & Anthropic SDK).
func (h *Handler) HandleAnthropicMessages(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	raw, err := readBodyLimited(r, 64<<20)
	if err != nil {
		writeAnthropicError(w, http.StatusBadRequest, "invalid_request_error", "failed to read request body")
		return
	}

	var req struct {
		Model         string           `json:"model"`
		System        any              `json:"system"`
		Messages      []map[string]any `json:"messages"`
		MaxTokens     int              `json:"max_tokens"`
		Stream        bool             `json:"stream"`
		Temperature   *float64         `json:"temperature"`
		TopP          *float64         `json:"top_p"`
		StopSequences []string         `json:"stop_sequences"`
		Tools         []any            `json:"tools"`
		ToolChoice    any              `json:"tool_choice"`
		Thinking      map[string]any   `json:"thinking"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		writeAnthropicError(w, http.StatusBadRequest, "invalid_request_error", "invalid JSON: "+err.Error())
		return
	}
	if len(req.Messages) == 0 {
		writeAnthropicError(w, http.StatusBadRequest, "invalid_request_error", "messages must not be empty")
		return
	}

	messages := anthropicToChatMessages(req.System, req.Messages)
	tools, enableSearch := anthropicToolsToChatTools(req.Tools)
	effort := anthropicThinkingToEffort(req.Thinking)

	if enableSearch && rejectQwenMediaSearch(w, r, "web search") {
		return
	}
	sel, err := h.channelSelect(r.Context(), r, req.Model, false)
	if err != nil {
		st, _, aType := channelSelectFailure(err)
		recordLog(h.Logs, LogEntry{
			Protocol: "anthropic", Method: r.Method, Path: r.URL.Path,
			Model: req.Model, Status: st,
			Stream: req.Stream, LatencyMs: time.Since(started).Milliseconds(), Error: err.Error(),
		})
		writeAnthropicError(w, st, aType, err.Error())
		return
	}

	cfg := h.Router.Store.Config()
	var stopVal any
	if len(req.StopSequences) > 0 {
		stopVal = req.StopSequences
	}
	upReq := upstream.ChatRequest{
		Account:         sel.Account,
		Model:           sel.UpstreamModel,
		ConversationID:  strings.TrimSpace(r.Header.Get("X-Conversation-ID")),
		Messages:        messages,
		Tools:           tools,
		ToolChoice:      req.ToolChoice,
		Temperature:     req.Temperature,
		TopP:            req.TopP,
		MaxTokens:       req.MaxTokens,
		ReasoningEffort: effort,
		DefaultEffort:   h.Router.DefaultEffort(sel.Account.ID, sel.UpstreamModel),
		Stop:            stopVal,
		Desensitize:     cfg.Desensitize,
	}

	msgID := "msg_" + config.RandomHex(12)
	responseModel := req.Model
	if responseModel == "" {
		responseModel = sel.UpstreamModel
	}

	if !req.Stream {
		res, err := h.ExecuteChatWithSearch(r.Context(), &upReq, enableSearch, nil)
		if err != nil {
			st := httpStatusFromError(err)
			recordLog(h.Logs, LogEntry{
				Protocol: "anthropic", Method: r.Method, Path: r.URL.Path,
				Model: responseModel, Product: sel.Product, AccountLabel: upReq.Account.Label, AccountID: upReq.Account.ID, DispatchTrace: *upReq.Trace, ErrorKind: errorKind(err),
				FirstTokenMs: res.FirstTokenMs, PromptTokens: res.Usage.PromptTokens, OutputTokens: res.Usage.CompletionTokens, CachedTokens: res.Usage.CachedTokens, UsageKnown: res.Usage.Reported,
				Status: st, Stream: false, LatencyMs: time.Since(started).Milliseconds(), Error: err.Error(),
			})
			writeAnthropicError(w, st, "api_error", err.Error())
			return
		}
		blocks := buildAnthropicBlocks(res)
		stopReason := mapFinishToAnthropic(res.FinishReason, len(res.ToolCalls) > 0)
		recordLog(h.Logs, LogEntry{
			Protocol: "anthropic", Method: r.Method, Path: r.URL.Path,
			Model: responseModel, Product: sel.Product, AccountLabel: upReq.Account.Label, AccountID: upReq.Account.ID, DispatchTrace: *upReq.Trace, ErrorKind: errorKind(err),
			Status: http.StatusOK, Stream: false,
			FirstTokenMs: res.FirstTokenMs, LatencyMs: time.Since(started).Milliseconds(),
			PromptTokens: res.Usage.PromptTokens, OutputTokens: res.Usage.CompletionTokens, CachedTokens: res.Usage.CachedTokens, UsageKnown: res.Usage.Reported,
		})
		writeJSON(w, http.StatusOK, map[string]any{
			"id":            msgID,
			"type":          "message",
			"role":          "assistant",
			"model":         responseModel,
			"content":       blocks,
			"stop_reason":   stopReason,
			"stop_sequence": nil,
			"usage": map[string]any{
				"input_tokens":            res.Usage.PromptTokens,
				"output_tokens":           res.Usage.CompletionTokens,
				"cache_read_input_tokens": res.Usage.CachedTokens,
			},
		})
		return
	}

	// Strict Anthropic SSE state machine.
	var flusher http.Flusher
	headersSent := false
	nextBlockIdx := 0
	openBlockType := "" // "" | "thinking" | "text" | "tool_use"
	openBlockIdx := -1

	ensureStream := func() {
		if headersSent {
			return
		}
		flusher = setupSSEHeaders(w)
		headersSent = true
		writeSSENamed(w, flusher, "message_start", map[string]any{
			"type": "message_start",
			"message": map[string]any{
				"id":            msgID,
				"type":          "message",
				"role":          "assistant",
				"model":         responseModel,
				"content":       []any{},
				"stop_reason":   nil,
				"stop_sequence": nil,
				"usage": map[string]any{
					"input_tokens":  0,
					"output_tokens": 0,
				},
			},
		})
	}

	closeCurrentBlock := func() {
		if openBlockType == "" {
			return
		}
		writeSSENamed(w, flusher, "content_block_stop", map[string]any{
			"type":  "content_block_stop",
			"index": openBlockIdx,
		})
		openBlockType = ""
		openBlockIdx = -1
	}

	res, err := h.ExecuteChatWithSearch(r.Context(), &upReq, enableSearch, func(ev upstream.StreamEvent) {
		switch ev.Type {
		case "thinking":
			ensureStream()
			if openBlockType != "thinking" {
				closeCurrentBlock()
				openBlockIdx = nextBlockIdx
				nextBlockIdx++
				openBlockType = "thinking"
				writeSSENamed(w, flusher, "content_block_start", map[string]any{
					"type":          "content_block_start",
					"index":         openBlockIdx,
					"content_block": map[string]any{"type": "thinking", "thinking": ""},
				})
			}
			writeSSENamed(w, flusher, "content_block_delta", map[string]any{
				"type":  "content_block_delta",
				"index": openBlockIdx,
				"delta": map[string]any{"type": "thinking_delta", "thinking": ev.Thinking},
			})

		case "text":
			ensureStream()
			if openBlockType != "text" {
				closeCurrentBlock()
				openBlockIdx = nextBlockIdx
				nextBlockIdx++
				openBlockType = "text"
				writeSSENamed(w, flusher, "content_block_start", map[string]any{
					"type":          "content_block_start",
					"index":         openBlockIdx,
					"content_block": map[string]any{"type": "text", "text": ""},
				})
			}
			writeSSENamed(w, flusher, "content_block_delta", map[string]any{
				"type":  "content_block_delta",
				"index": openBlockIdx,
				"delta": map[string]any{"type": "text_delta", "text": ev.Text},
			})

		case "tool_delta":
			// Interleaved upstream calls cannot share an Anthropic block.
			// Emit each assembled call in order after the stream is complete.
			ensureStream()

		}
	})

	if err != nil {
		st := httpStatusFromError(err)
		recordLog(h.Logs, LogEntry{
			Protocol: "anthropic", Method: r.Method, Path: r.URL.Path,
			Model: responseModel, Product: sel.Product, AccountLabel: upReq.Account.Label, AccountID: upReq.Account.ID, DispatchTrace: *upReq.Trace, ErrorKind: errorKind(err),
			FirstTokenMs: res.FirstTokenMs, PromptTokens: res.Usage.PromptTokens, OutputTokens: res.Usage.CompletionTokens, CachedTokens: res.Usage.CachedTokens, UsageKnown: res.Usage.Reported,
			Status: st, Stream: true, LatencyMs: time.Since(started).Milliseconds(), Error: err.Error(),
		})
		if !headersSent {
			writeAnthropicError(w, st, "api_error", err.Error())
		} else {
			writeSSENamed(w, flusher, "error", map[string]any{
				"type":  "error",
				"error": map[string]any{"type": "api_error", "message": err.Error()},
			})
		}
		return
	}

	ensureStream()
	closeCurrentBlock()
	for _, tc := range res.ToolCalls {
		writeSSENamed(w, flusher, "content_block_start", map[string]any{
			"type": "content_block_start", "index": nextBlockIdx,
			"content_block": map[string]any{"type": "tool_use", "id": tc.ID, "name": tc.Name, "input": map[string]any{}},
		})
		if tc.Arguments != "" {
			writeSSENamed(w, flusher, "content_block_delta", map[string]any{
				"type": "content_block_delta", "index": nextBlockIdx,
				"delta": map[string]any{"type": "input_json_delta", "partial_json": tc.Arguments},
			})
		}
		writeSSENamed(w, flusher, "content_block_stop", map[string]any{"type": "content_block_stop", "index": nextBlockIdx})
		nextBlockIdx++
	}
	stopReason := mapFinishToAnthropic(res.FinishReason, len(res.ToolCalls) > 0)
	writeSSENamed(w, flusher, "message_delta", map[string]any{
		"type": "message_delta",
		"delta": map[string]any{
			"stop_reason":   stopReason,
			"stop_sequence": nil,
		},
		"usage": map[string]any{
			"input_tokens":            res.Usage.PromptTokens,
			"output_tokens":           res.Usage.CompletionTokens,
			"cache_read_input_tokens": res.Usage.CachedTokens,
		},
	})
	writeSSENamed(w, flusher, "message_stop", map[string]any{"type": "message_stop"})

	recordLog(h.Logs, LogEntry{
		Protocol: "anthropic", Method: r.Method, Path: r.URL.Path,
		Model: responseModel, Product: sel.Product, AccountLabel: upReq.Account.Label, AccountID: upReq.Account.ID, DispatchTrace: *upReq.Trace, ErrorKind: errorKind(err),
		Status: http.StatusOK, Stream: true,
		FirstTokenMs: res.FirstTokenMs, LatencyMs: time.Since(started).Milliseconds(),
		PromptTokens: res.Usage.PromptTokens, OutputTokens: res.Usage.CompletionTokens, CachedTokens: res.Usage.CachedTokens, UsageKnown: res.Usage.Reported,
	})
}

// HandleAnthropicCountTokens serves POST /v1/messages/count_tokens.
func (h *Handler) HandleAnthropicCountTokens(w http.ResponseWriter, r *http.Request) {
	raw, err := readBodyLimited(r, 32<<20)
	if err != nil {
		writeAnthropicError(w, http.StatusBadRequest, "invalid_request_error", "failed to read body")
		return
	}
	var req struct {
		System   any              `json:"system"`
		Messages []map[string]any `json:"messages"`
		Tools    []any            `json:"tools"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		est := max(1, utf8.RuneCount(raw)/4)
		writeJSON(w, http.StatusOK, map[string]any{"input_tokens": est})
		return
	}
	var asciiChars, nonASCIIChars int
	addText := func(s string) {
		for _, ch := range s {
			if ch <= unicode.MaxASCII {
				asciiChars++
			} else {
				nonASCIIChars++
			}
		}
	}
	addText(extractAnthropicSystem(req.System))
	for _, m := range anthropicToChatMessages(nil, req.Messages) {
		switch c := m["content"].(type) {
		case string:
			addText(c)
		default:
			if b, err := json.Marshal(c); err == nil {
				addText(string(b))
			}
		}
	}
	if len(req.Tools) > 0 {
		if b, err := json.Marshal(req.Tools); err == nil {
			addText(string(b))
		}
	}
	// ~4 ASCII chars/token, ~1.5 CJK chars/token (nonASCII*2/3).
	est := max(1, (asciiChars+3)/4+(nonASCIIChars*2+2)/3)
	writeJSON(w, http.StatusOK, map[string]any{"input_tokens": est})
}

func buildAnthropicBlocks(res upstream.ChatResult) []map[string]any {
	blocks := make([]map[string]any, 0, 2+len(res.ToolCalls))
	if res.Reasoning != "" {
		blocks = append(blocks, map[string]any{
			"type":     "thinking",
			"thinking": res.Reasoning,
		})
	}
	if res.Content != "" || len(res.ToolCalls) == 0 {
		blocks = append(blocks, map[string]any{
			"type": "text",
			"text": res.Content,
		})
	}
	for _, tc := range res.ToolCalls {
		var inputObj any = map[string]any{}
		if strings.TrimSpace(tc.Arguments) != "" {
			var parsed any
			if err := json.Unmarshal([]byte(tc.Arguments), &parsed); err == nil {
				inputObj = parsed
			}
		}
		blocks = append(blocks, map[string]any{
			"type":  "tool_use",
			"id":    tc.ID,
			"name":  tc.Name,
			"input": inputObj,
		})
	}
	return blocks
}

func mapFinishToAnthropic(finishReason string, hasTools bool) string {
	if hasTools || finishReason == "tool_calls" {
		return "tool_use"
	}
	switch finishReason {
	case "length":
		return "max_tokens"
	case "stop_sequence":
		return "stop_sequence"
	default:
		return "end_turn"
	}
}

func anthropicThinkingToEffort(thinking map[string]any) string {
	if thinking == nil {
		return ""
	}
	t := strings.ToLower(fmt.Sprint(thinking["type"]))
	if t == "disabled" {
		return "none"
	}
	if t == "enabled" || t == "adaptive" {
		if b, ok := thinking["budget_tokens"].(float64); ok {
			switch {
			case b <= 4096:
				return "low"
			case b >= 16000:
				return "max"
			default:
				return "high"
			}
		}
		return "high"
	}
	return ""
}

func anthropicToolsToChatTools(rawTools []any) ([]any, bool) {
	var out []any
	enableSearch := false
	for _, raw := range rawTools {
		tm, _ := raw.(map[string]any)
		if tm == nil {
			continue
		}
		tt := strings.ToLower(fmt.Sprint(tm["type"]))
		if strings.HasPrefix(tt, "web_search") {
			enableSearch = true
			continue
		}
		name, _ := tm["name"].(string)
		if name == "" {
			continue
		}
		fn := map[string]any{
			"name":        name,
			"description": tm["description"],
			"parameters":  tm["input_schema"],
		}
		out = append(out, map[string]any{
			"type":     "function",
			"function": fn,
		})
	}
	return out, enableSearch
}

func anthropicToChatMessages(system any, messages []map[string]any) []map[string]any {
	var out []map[string]any

	// Convert system string or array of text blocks.
	if sysStr := extractAnthropicSystem(system); sysStr != "" {
		out = append(out, map[string]any{"role": "system", "content": sysStr})
	}

	for _, m := range messages {
		role := strings.ToLower(strings.TrimSpace(fmt.Sprint(m["role"])))
		if role == "" {
			role = "user"
		}
		switch content := m["content"].(type) {
		case string:
			out = append(out, map[string]any{"role": role, "content": content})
		case []any:
			if role == "assistant" {
				out = append(out, convertAnthropicAssistantBlocks(content))
			} else {
				out = append(out, convertAnthropicUserBlocks(content)...)
			}
		default:
			out = append(out, map[string]any{"role": role, "content": ""})
		}
	}
	return out
}

func extractAnthropicSystem(sys any) string {
	switch s := sys.(type) {
	case string:
		return s
	case []any:
		var parts []string
		for _, item := range s {
			if m, ok := item.(map[string]any); ok {
				if txt, ok := m["text"].(string); ok && txt != "" {
					parts = append(parts, txt)
				}
			}
		}
		return strings.Join(parts, "\n\n")
	default:
		return ""
	}
}

func convertAnthropicAssistantBlocks(blocks []any) map[string]any {
	var textParts []string
	var thinkParts []string
	var toolCalls []any

	for _, raw := range blocks {
		b, _ := raw.(map[string]any)
		if b == nil {
			continue
		}
		switch fmt.Sprint(b["type"]) {
		case "text":
			if t, ok := b["text"].(string); ok {
				textParts = append(textParts, t)
			}
		case "thinking":
			if t, ok := b["thinking"].(string); ok {
				thinkParts = append(thinkParts, t)
			}
		case "tool_use":
			argsBytes, _ := json.Marshal(b["input"])
			toolCalls = append(toolCalls, map[string]any{
				"id":   fmt.Sprint(b["id"]),
				"type": "function",
				"function": map[string]any{
					"name":      fmt.Sprint(b["name"]),
					"arguments": string(argsBytes),
				},
			})
		}
	}

	msg := map[string]any{
		"role":    "assistant",
		"content": strings.Join(textParts, ""),
	}
	if len(thinkParts) > 0 {
		msg["reasoning_content"] = strings.Join(thinkParts, "\n")
	}
	if len(toolCalls) > 0 {
		msg["tool_calls"] = toolCalls
	}
	return msg
}

func convertAnthropicUserBlocks(blocks []any) []map[string]any {
	var out []map[string]any
	var userParts []any
	allText := true
	var textOnly []string

	flushUser := func() {
		if len(userParts) == 0 {
			return
		}
		if allText {
			out = append(out, map[string]any{"role": "user", "content": strings.Join(textOnly, "\n")})
		} else {
			out = append(out, map[string]any{"role": "user", "content": userParts})
		}
		userParts = nil
		textOnly = nil
		allText = true
	}

	for _, raw := range blocks {
		b, _ := raw.(map[string]any)
		if b == nil {
			continue
		}
		switch fmt.Sprint(b["type"]) {
		case "tool_result":
			flushUser()
			resultStr := ""
			switch c := b["content"].(type) {
			case string:
				resultStr = c
			case []any:
				var parts []string
				for _, sub := range c {
					if sm, ok := sub.(map[string]any); ok {
						if txt, ok := sm["text"].(string); ok {
							parts = append(parts, txt)
						}
					}
				}
				resultStr = strings.Join(parts, "\n")
			default:
				rawJSON, _ := json.Marshal(c)
				resultStr = string(rawJSON)
			}
			out = append(out, map[string]any{
				"role":         "tool",
				"tool_call_id": fmt.Sprint(b["tool_use_id"]),
				"content":      resultStr,
			})
		case "text":
			if t, ok := b["text"].(string); ok {
				userParts = append(userParts, map[string]any{"type": "text", "text": t})
				textOnly = append(textOnly, t)
			}
		case "image":
			allText = false
			if src, ok := b["source"].(map[string]any); ok {
				srcType := fmt.Sprint(src["type"])
				if srcType == "base64" {
					mt := fmt.Sprint(src["media_type"])
					if mt == "" || mt == "<nil>" {
						mt = "image/png"
					}
					dataURL := fmt.Sprintf("data:%s;base64,%s", mt, fmt.Sprint(src["data"]))
					userParts = append(userParts, map[string]any{
						"type":      "image_url",
						"image_url": map[string]any{"url": dataURL},
					})
				} else if srcType == "url" {
					userParts = append(userParts, map[string]any{
						"type":      "image_url",
						"image_url": map[string]any{"url": fmt.Sprint(src["url"])},
					})
				}
			}
		}
	}
	flushUser()
	return out
}
