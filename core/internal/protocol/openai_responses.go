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

// HandleOpenAIResponses serves POST /v1/responses (Codex CLI & OpenAI Responses API).
func (h *Handler) HandleOpenAIResponses(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	raw, err := readBodyLimited(r, 64<<20)
	if err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "failed to read request body")
		return
	}

	var req struct {
		Model           string         `json:"model"`
		Instructions    string         `json:"instructions"`
		Input           any            `json:"input"`
		Stream          bool           `json:"stream"`
		Tools           []any          `json:"tools"`
		ToolChoice      any            `json:"tool_choice"`
		Temperature     *float64       `json:"temperature"`
		TopP            *float64       `json:"top_p"`
		MaxOutputTokens int            `json:"max_output_tokens"`
		Reasoning       map[string]any `json:"reasoning"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid JSON: "+err.Error())
		return
	}

	messages := responsesInputToMessages(req.Instructions, req.Input)
	if len(messages) == 0 {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "input must not be empty")
		return
	}

	tools, enableSearch := responsesToolsToChatTools(req.Tools)
	if enableSearch && rejectQwenMediaSearch(w, r, "web search") {
		return
	}
	sel, err := h.channelSelect(r.Context(), r, req.Model, false)
	if err != nil {
		st, code, _ := channelSelectFailure(err)
		recordLog(h.Logs, LogEntry{
			Protocol: "openai-responses", Method: r.Method, Path: r.URL.Path,
			Model: req.Model, Status: st,
			Stream: req.Stream, LatencyMs: time.Since(started).Milliseconds(), Error: err.Error(),
		})
		writeOpenAIError(w, st, code, err.Error())
		return
	}

	cfg := h.Router.Store.Config()
	effort := ""
	if req.Reasoning != nil {
		if e, ok := req.Reasoning["effort"].(string); ok {
			effort = e
		}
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
		MaxTokens:       req.MaxOutputTokens,
		ReasoningEffort: effort,
		Reasoning:       req.Reasoning,
		DefaultEffort:   h.Router.DefaultEffort(sel.Account.ID, sel.UpstreamModel),
		Desensitize:     cfg.Desensitize,
	}

	respID := "resp_" + config.RandomHex(12)
	createdAt := time.Now().Unix()
	responseModel := req.Model
	if responseModel == "" {
		responseModel = sel.UpstreamModel
	}

	if !req.Stream {
		res, err := h.ExecuteChatWithSearch(r.Context(), &upReq, enableSearch, nil)
		if err != nil {
			st := httpStatusFromError(err)
			recordLog(h.Logs, LogEntry{
				Protocol: "openai-responses", Method: r.Method, Path: r.URL.Path,
				Model: responseModel, Product: sel.Product, AccountLabel: upReq.Account.Label, AccountID: upReq.Account.ID, DispatchTrace: *upReq.Trace, ErrorKind: errorKind(err),
				FirstTokenMs: res.FirstTokenMs, PromptTokens: res.Usage.PromptTokens, OutputTokens: res.Usage.CompletionTokens, CachedTokens: res.Usage.CachedTokens, UsageKnown: res.Usage.Reported,
				Status: st, Stream: false, LatencyMs: time.Since(started).Milliseconds(), Error: err.Error(),
			})
			writeOpenAIError(w, st, "upstream_error", err.Error())
			return
		}
		obj := buildResponsesObject(respID, createdAt, responseModel, "completed", res)
		recordLog(h.Logs, LogEntry{
			Protocol: "openai-responses", Method: r.Method, Path: r.URL.Path,
			Model: responseModel, Product: sel.Product, AccountLabel: upReq.Account.Label, AccountID: upReq.Account.ID, DispatchTrace: *upReq.Trace, ErrorKind: errorKind(err),
			Status: http.StatusOK, Stream: false,
			FirstTokenMs: res.FirstTokenMs, LatencyMs: time.Since(started).Milliseconds(),
			PromptTokens: res.Usage.PromptTokens, OutputTokens: res.Usage.CompletionTokens, CachedTokens: res.Usage.CachedTokens, UsageKnown: res.Usage.Reported,
		})
		writeJSON(w, http.StatusOK, obj)
		return
	}

	// Streaming Responses SSE with standard named events.
	var flusher http.Flusher
	headersSent := false
	seq := 0
	nextSeq := func() int {
		s := seq
		seq++
		return s
	}

	var reasoningItemID, messageItemID string

	reasoningStarted := false

	reasoningOutIdx := -1
	messageStarted := false
	messageOutIdx := -1
	nextOutIdx := 0

	type activeCall struct {
		itemID string
		callID string
		name   string
		outIdx int
		args   strings.Builder
	}
	activeCalls := map[int]*activeCall{}
	var callOrder []int

	var fullThinking strings.Builder
	var fullText strings.Builder

	ensureStream := func() {
		if headersSent {
			return
		}
		flusher = setupSSEHeaders(w)
		headersSent = true
		baseResp := map[string]any{
			"id": respID, "object": "response", "created_at": createdAt,
			"model": responseModel, "status": "in_progress", "output": []any{},
		}
		writeSSENamed(w, flusher, "response.created", map[string]any{
			"type": "response.created", "sequence_number": nextSeq(), "response": baseResp,
		})
		writeSSENamed(w, flusher, "response.in_progress", map[string]any{
			"type": "response.in_progress", "sequence_number": nextSeq(), "response": baseResp,
		})
	}

	// Final output reuses the exact items (including IDs and order) sent over SSE.
	output := make([]any, 0)
	finishItem := func(idx int, item map[string]any) {
		for len(output) <= idx {
			output = append(output, nil)
		}
		output[idx] = item
		writeSSENamed(w, flusher, "response.output_item.done", map[string]any{"type": "response.output_item.done", "sequence_number": nextSeq(), "output_index": idx, "item": item})
	}
	closeReasoning := func() {
		if !reasoningStarted {
			return
		}
		reasoningStarted = false
		txt := fullThinking.String()
		writeSSENamed(w, flusher, "response.reasoning_summary_text.done", map[string]any{
			"type": "response.reasoning_summary_text.done", "sequence_number": nextSeq(),
			"item_id": reasoningItemID, "output_index": reasoningOutIdx, "summary_index": 0, "text": txt,
		})
		finishItem(reasoningOutIdx, map[string]any{
			"id": reasoningItemID, "type": "reasoning", "status": "completed",
			"summary": []map[string]any{{"type": "summary_text", "text": txt}},
		})
	}

	closeMessage := func() {
		if !messageStarted {
			return
		}
		txt := fullText.String()
		writeSSENamed(w, flusher, "response.output_text.done", map[string]any{
			"type": "response.output_text.done", "sequence_number": nextSeq(),
			"item_id": messageItemID, "output_index": messageOutIdx, "content_index": 0, "text": txt,
		})
		writeSSENamed(w, flusher, "response.content_part.done", map[string]any{
			"type": "response.content_part.done", "sequence_number": nextSeq(),
			"item_id": messageItemID, "output_index": messageOutIdx, "content_index": 0,
			"part": map[string]any{"type": "output_text", "text": txt, "annotations": []any{}},
		})
		finishItem(messageOutIdx, map[string]any{
			"id": messageItemID, "type": "message", "role": "assistant", "status": "completed",
			"content": []map[string]any{{"type": "output_text", "text": txt, "annotations": []any{}}},
		})
		messageStarted = false
	}

	res, err := h.ExecuteChatWithSearch(r.Context(), &upReq, enableSearch, func(ev upstream.StreamEvent) {
		switch ev.Type {
		case "thinking":
			ensureStream()
			closeMessage()
			if !reasoningStarted {
				reasoningStarted = true
				reasoningItemID = "rs_" + config.RandomHex(8)
				fullThinking.Reset()
				reasoningOutIdx = nextOutIdx
				nextOutIdx++
				writeSSENamed(w, flusher, "response.output_item.added", map[string]any{
					"type": "response.output_item.added", "sequence_number": nextSeq(),
					"output_index": reasoningOutIdx,
					"item": map[string]any{
						"id": reasoningItemID, "type": "reasoning", "status": "in_progress", "summary": []any{},
					},
				})
			}
			fullThinking.WriteString(ev.Thinking)
			writeSSENamed(w, flusher, "response.reasoning_summary_text.delta", map[string]any{
				"type": "response.reasoning_summary_text.delta", "sequence_number": nextSeq(),
				"item_id": reasoningItemID, "output_index": reasoningOutIdx, "summary_index": 0, "delta": ev.Thinking,
			})
		case "text":
			ensureStream()
			closeReasoning()
			if !messageStarted {
				messageStarted = true
				messageItemID = "msg_" + config.RandomHex(8)
				fullText.Reset()
				messageOutIdx = nextOutIdx
				nextOutIdx++
				writeSSENamed(w, flusher, "response.output_item.added", map[string]any{
					"type": "response.output_item.added", "sequence_number": nextSeq(),
					"output_index": messageOutIdx,
					"item": map[string]any{
						"id": messageItemID, "type": "message", "role": "assistant", "status": "in_progress", "content": []any{},
					},
				})
				writeSSENamed(w, flusher, "response.content_part.added", map[string]any{
					"type": "response.content_part.added", "sequence_number": nextSeq(),
					"item_id": messageItemID, "output_index": messageOutIdx, "content_index": 0,
					"part": map[string]any{"type": "output_text", "text": "", "annotations": []any{}},
				})
			}
			fullText.WriteString(ev.Text)
			writeSSENamed(w, flusher, "response.output_text.delta", map[string]any{
				"type": "response.output_text.delta", "sequence_number": nextSeq(),
				"item_id": messageItemID, "output_index": messageOutIdx, "content_index": 0, "delta": ev.Text,
			})
		case "tool_delta":
			ensureStream()
			closeReasoning()
			closeMessage()
			ac, exists := activeCalls[ev.ToolIndex]
			if !exists {
				ac = &activeCall{
					itemID: "fc_" + config.RandomHex(8),
					callID: ev.ToolID,
					name:   ev.ToolName,
					outIdx: nextOutIdx,
				}
				nextOutIdx++
				activeCalls[ev.ToolIndex] = ac
				callOrder = append(callOrder, ev.ToolIndex)
				writeSSENamed(w, flusher, "response.output_item.added", map[string]any{
					"type": "response.output_item.added", "sequence_number": nextSeq(),
					"output_index": ac.outIdx,
					"item": map[string]any{
						"id": ac.itemID, "type": "function_call", "status": "in_progress",
						"call_id": ac.callID, "name": ac.name, "arguments": "",
					},
				})
			} else if ev.ToolName != "" {
				ac.name += ev.ToolName
			}
			if ev.ToolArgsDelta != "" {
				ac.args.WriteString(ev.ToolArgsDelta)
				writeSSENamed(w, flusher, "response.function_call_arguments.delta", map[string]any{
					"type": "response.function_call_arguments.delta", "sequence_number": nextSeq(),
					"item_id": ac.itemID, "output_index": ac.outIdx, "delta": ev.ToolArgsDelta,
				})
			}
		}
	})

	if err != nil {
		st := httpStatusFromError(err)
		recordLog(h.Logs, LogEntry{
			Protocol: "openai-responses", Method: r.Method, Path: r.URL.Path,
			Model: responseModel, Product: sel.Product, AccountLabel: upReq.Account.Label, AccountID: upReq.Account.ID, DispatchTrace: *upReq.Trace, ErrorKind: errorKind(err),
			FirstTokenMs: res.FirstTokenMs, PromptTokens: res.Usage.PromptTokens, OutputTokens: res.Usage.CompletionTokens, CachedTokens: res.Usage.CachedTokens, UsageKnown: res.Usage.Reported,
			Status: st, Stream: true, LatencyMs: time.Since(started).Milliseconds(), Error: err.Error(),
		})
		if !headersSent {
			writeOpenAIError(w, st, "upstream_error", err.Error())
		} else {
			writeSSENamed(w, flusher, "response.failed", map[string]any{
				"type": "response.failed", "sequence_number": nextSeq(),
				"response": map[string]any{
					"id": respID, "object": "response", "status": "failed",
					"error": map[string]any{"code": "upstream_error", "message": err.Error()},
				},
			})
		}
		return
	}

	ensureStream()
	closeReasoning()
	closeMessage()
	for _, idx := range callOrder {
		ac := activeCalls[idx]
		argsStr := ac.args.String()
		writeSSENamed(w, flusher, "response.function_call_arguments.done", map[string]any{
			"type": "response.function_call_arguments.done", "sequence_number": nextSeq(),
			"item_id": ac.itemID, "output_index": ac.outIdx, "arguments": argsStr,
		})
		finishItem(ac.outIdx, map[string]any{
			"id": ac.itemID, "type": "function_call", "status": "completed",
			"call_id": ac.callID, "name": ac.name, "arguments": argsStr,
		})
	}

	finalObj := responsesObject(respID, createdAt, responseModel, "completed", res, output)
	writeSSENamed(w, flusher, "response.completed", map[string]any{
		"type": "response.completed", "sequence_number": nextSeq(), "response": finalObj,
	})
	recordLog(h.Logs, LogEntry{
		Protocol: "openai-responses", Method: r.Method, Path: r.URL.Path,
		Model: responseModel, Product: sel.Product, AccountLabel: upReq.Account.Label, AccountID: upReq.Account.ID, DispatchTrace: *upReq.Trace, ErrorKind: errorKind(err),
		Status: http.StatusOK, Stream: true,
		FirstTokenMs: res.FirstTokenMs, LatencyMs: time.Since(started).Milliseconds(),
		PromptTokens: res.Usage.PromptTokens, OutputTokens: res.Usage.CompletionTokens, CachedTokens: res.Usage.CachedTokens, UsageKnown: res.Usage.Reported,
	})
}

func buildResponsesObject(id string, createdAt int64, model, status string, res upstream.ChatResult) map[string]any {
	output := make([]any, 0, 2+len(res.ToolCalls))
	if res.Reasoning != "" {
		output = append(output, map[string]any{
			"id":      "rs_" + config.RandomHex(8),
			"type":    "reasoning",
			"status":  "completed",
			"summary": []map[string]any{{"type": "summary_text", "text": res.Reasoning}},
		})
	}
	if res.Content != "" || len(res.ToolCalls) == 0 {
		output = append(output, map[string]any{
			"id":     "msg_" + config.RandomHex(8),
			"type":   "message",
			"role":   "assistant",
			"status": "completed",
			"content": []map[string]any{{
				"type":        "output_text",
				"text":        res.Content,
				"annotations": []any{},
			}},
		})
	}
	for _, tc := range res.ToolCalls {
		output = append(output, map[string]any{
			"id":        "fc_" + config.RandomHex(8),
			"type":      "function_call",
			"status":    "completed",
			"call_id":   tc.ID,
			"name":      tc.Name,
			"arguments": tc.Arguments,
		})
	}
	return responsesObject(id, createdAt, model, status, res, output)
}
func responsesObject(id string, createdAt int64, model, status string, res upstream.ChatResult, output []any) map[string]any {
	return map[string]any{
		"id":          id,
		"object":      "response",
		"created_at":  createdAt,
		"model":       model,
		"status":      status,
		"output":      output,
		"output_text": res.Content,
		"usage": map[string]any{
			"input_tokens":  res.Usage.PromptTokens,
			"output_tokens": res.Usage.CompletionTokens,
			"total_tokens":  res.Usage.TotalTokens,
			"input_tokens_details": map[string]any{
				"cached_tokens": res.Usage.CachedTokens,
			},
			"output_tokens_details": map[string]any{
				"reasoning_tokens": res.Usage.ReasoningTokens,
			},
		},
	}
}

func responsesInputToMessages(instructions string, input any) []map[string]any {
	var msgs []map[string]any
	if strings.TrimSpace(instructions) != "" {
		msgs = append(msgs, map[string]any{
			"role":    "system",
			"content": instructions,
		})
	}
	switch v := input.(type) {
	case string:
		if strings.TrimSpace(v) != "" {
			msgs = append(msgs, map[string]any{"role": "user", "content": v})
		}
	case []any:
		var pendingToolCalls []any
		flushPendingCalls := func() {
			if len(pendingToolCalls) == 0 {
				return
			}
			msgs = append(msgs, map[string]any{
				"role":       "assistant",
				"content":    "",
				"tool_calls": pendingToolCalls,
			})
			pendingToolCalls = nil
		}
		for _, raw := range v {
			item, _ := raw.(map[string]any)
			if item == nil {
				continue
			}
			itemType := strings.ToLower(fmt.Sprint(item["type"]))
			switch itemType {
			case "function_call":
				pendingToolCalls = append(pendingToolCalls, map[string]any{
					"id":   fmt.Sprint(item["call_id"]),
					"type": "function",
					"function": map[string]any{
						"name":      fmt.Sprint(item["name"]),
						"arguments": fmt.Sprint(item["arguments"]),
					},
				})
			case "function_call_output":
				flushPendingCalls()
				outStr := ""
				switch o := item["output"].(type) {
				case string:
					outStr = o
				default:
					b, _ := json.Marshal(o)
					outStr = string(b)
				}
				msgs = append(msgs, map[string]any{
					"role":         "tool",
					"tool_call_id": fmt.Sprint(item["call_id"]),
					"content":      outStr,
				})
			case "reasoning":
				// Historical reasoning summary; skip standalone item or attach if needed.
			default:
				flushPendingCalls()
				role := strings.ToLower(strings.TrimSpace(fmt.Sprint(item["role"])))
				if role == "" || role == "<nil>" {
					role = "user"
				}
				content := convertResponsesContent(item["content"])
				msgs = append(msgs, map[string]any{
					"role":    role,
					"content": content,
				})
			}
		}
		flushPendingCalls()
	}
	return msgs
}

func convertResponsesContent(c any) any {
	switch v := c.(type) {
	case string:
		return v
	case []any:
		var parts []any
		allText := true
		var textOnly []string
		for _, raw := range v {
			m, _ := raw.(map[string]any)
			if m == nil {
				continue
			}
			t := strings.ToLower(fmt.Sprint(m["type"]))
			switch t {
			case "input_text", "output_text", "text":
				txt, _ := m["text"].(string)
				parts = append(parts, map[string]any{"type": "text", "text": txt})
				textOnly = append(textOnly, txt)
			case "input_image", "image_url":
				allText = false
				imgURL := ""
				if s, ok := m["image_url"].(string); ok {
					imgURL = s
				} else if im, ok := m["image_url"].(map[string]any); ok {
					imgURL, _ = im["url"].(string)
				}
				if imgURL != "" {
					parts = append(parts, map[string]any{
						"type":      "image_url",
						"image_url": map[string]any{"url": imgURL},
					})
				}
			}
		}
		if allText && len(textOnly) > 0 {
			return strings.Join(textOnly, "\n")
		}
		return parts
	default:
		return ""
	}
}

func responsesToolsToChatTools(rawTools []any) ([]any, bool) {
	var out []any
	enableSearch := false
	for _, raw := range rawTools {
		tm, _ := raw.(map[string]any)
		if tm == nil {
			continue
		}
		t := strings.ToLower(fmt.Sprint(tm["type"]))
		if strings.HasPrefix(t, "web_search") {
			enableSearch = true
			continue
		}
		if t == "function" {
			if _, hasFn := tm["function"]; hasFn {
				out = append(out, tm)
			} else {
				fn := map[string]any{
					"name":        tm["name"],
					"description": tm["description"],
					"parameters":  tm["parameters"],
				}
				out = append(out, map[string]any{
					"type":     "function",
					"function": fn,
				})
			}
		}
	}
	return out, enableSearch
}
