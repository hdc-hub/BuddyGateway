package upstream

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"buddy-gateway/internal/config"
)

const (
	chatCompletionsPath    = "/v2/chat/completions"
	maxSSELineBytes        = 16 << 20
	canonicalSystemMessage = "You are a helpful coding assistant."
)

type Client struct {
	HTTP *http.Client
}

func NewClient() *Client {
	tr := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   30 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          64,
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 180 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
	// Timeout=0 so long streaming/thinking turns are not cut off mid-stream.
	return &Client{
		HTTP: &http.Client{
			Timeout:   0,
			Transport: tr,
		},
	}
}

func ResolveBaseURL(product, site string) string {
	product = config.NormalizeProduct(product)
	site = config.NormalizeSite(site)
	if site == config.SiteDomestic {
		if product == config.ProductWorkBuddy {
			return "https://www.workbuddy.cn"
		}
		return "https://copilot.tencent.com"
	}
	if product == config.ProductWorkBuddy {
		return "https://www.workbuddy.ai"
	}
	return "https://www.codebuddy.ai"
}

func ResolveChatEndpoint(product, site string) string {
	return ResolveBaseURL(product, site) + chatCompletionsPath
}

func BuildHeaders(acc config.Account, endpoint, conversationID string) http.Header {
	reqID := config.RandomHex(16)
	msgID := config.RandomHex(16)
	if strings.TrimSpace(conversationID) == "" {
		conversationID = randomUUIDUpper()
	}
	domain := hostOf(endpoint)
	if domain == "" {
		domain = hostOf(ResolveBaseURL(acc.Product, acc.Site))
	}

	h := http.Header{}
	h.Set("Accept", "text/event-stream, application/json")
	h.Set("Content-Type", "application/json")
	h.Set("X-Requested-With", "XMLHttpRequest")
	h.Set("X-Agent-Intent", "craft")
	h.Set("X-Domain", domain)
	h.Set("X-Product", "SaaS")
	h.Set("X-User-Id", firstNonEmpty(acc.UserID, "anonymous"))
	h.Set("X-Conversation-ID", conversationID)
	h.Set("X-Conversation-Request-ID", reqID)
	h.Set("X-Conversation-Message-ID", msgID)
	h.Set("X-Request-ID", msgID)

	if config.NormalizeProduct(acc.Product) == config.ProductWorkBuddy {
		h.Set("X-IDE-Type", "VSCode")
		h.Set("X-IDE-Name", "VSCode")
		h.Set("X-IDE-Version", config.DefaultWorkBuddyIDEVersion)
		h.Set("X-Product-Version", config.DefaultWorkBuddyProductVer)
		h.Set("X-Env-ID", "production")
		h.Set("User-Agent", fmt.Sprintf("VSCode/%s WorkBuddy/%s", config.DefaultWorkBuddyIDEVersion, config.DefaultWorkBuddyProductVer))
	} else {
		h.Set("X-IDE-Type", "CLI")
		h.Set("X-IDE-Name", "CLI")
		h.Set("X-IDE-Version", config.DefaultIDEVersion)
		h.Set("User-Agent", fmt.Sprintf("CLI/%s CodeBuddy/%s", config.DefaultIDEVersion, config.DefaultIDEVersion))
	}

	if acc.EnterpriseID != "" {
		h.Set("X-Enterprise-Id", acc.EnterpriseID)
		h.Set("X-Tenant-Id", firstNonEmpty(acc.TenantID, acc.EnterpriseID))
	}
	if tok := strings.TrimSpace(acc.BearerToken); tok != "" {
		h.Set("Authorization", "Bearer "+tok)
	}
	return h
}

// ChatRequest is the protocol-neutral internal chat request sent to Tencent Buddy upstream.
type DispatchTrace struct {
	Initial      string `json:"initial,omitempty"`
	Attempts     int    `json:"attempts,omitempty"`
	SwitchReason string `json:"switchReason,omitempty"`
	RetryReason  string `json:"retryReason,omitempty"`
	Rounds       int    `json:"rounds,omitempty"`
}
type ChatRequest struct {
	Trace           *DispatchTrace
	Account         config.Account
	Model           string
	ConversationID  string
	Messages        []map[string]any
	Tools           []any
	ToolChoice      any
	Temperature     *float64
	TopP            *float64
	MaxTokens       int
	ReasoningEffort string
	Reasoning       map[string]any
	// DefaultEffort is used when the client did not specify an effort and the
	// model declares one in its catalog metadata (avoids upstream 11150).
	DefaultEffort string
	Stop          any
	Desensitize   bool
	FoldSystem    bool
}

type ToolCall struct {
	Index     int
	ID        string
	Type      string
	Name      string
	Arguments string
}

type Usage struct {
	Reported         bool `json:"-"`
	PromptTokens     int  `json:"prompt_tokens"`
	CompletionTokens int  `json:"completion_tokens"`
	TotalTokens      int  `json:"total_tokens"`
	CachedTokens     int  `json:"cached_tokens,omitempty"`
	ReasoningTokens  int  `json:"reasoning_tokens,omitempty"`
}

type StreamEvent struct {
	Type          string // "text" | "thinking" | "tool_delta" | "usage" | "finish"
	Text          string
	Thinking      string
	ToolIndex     int
	ToolID        string
	ToolName      string
	ToolArgsDelta string
	FinishReason  string
	Usage         *Usage
}

type ChatResult struct {
	Started      bool // content or tool deltas received, even on an early error
	ID           string
	Model        string
	Content      string
	Reasoning    string
	ToolCalls    []ToolCall
	FinishReason string
	Usage        Usage
	FirstTokenMs int64
	TotalMs      int64
}

type UpstreamError struct {
	Status     int
	Code       int
	Message    string
	RetryAfter string
}

func (e *UpstreamError) Error() string {
	if e.Code != 0 {
		return fmt.Sprintf("upstream HTTP %d (code %d): %s", e.Status, e.Code, e.Message)
	}
	return fmt.Sprintf("upstream HTTP %d: %s", e.Status, e.Message)
}

// ErrClientCanceled marks requests aborted by the downstream client (timeout,
// user cancel, CLI reconnect). These are not upstream failures.
var ErrClientCanceled = errors.New("client canceled the request")

func IsClientCanceled(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, ErrClientCanceled) {
		return true
	}
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "context canceled") || strings.Contains(s, "context deadline exceeded")
}

func (c *Client) Chat(ctx context.Context, req ChatRequest, onEvent func(StreamEvent)) (ChatResult, error) {
	// QwenWork uses a completely different wire protocol (Cosy signed requests
	// and double-wrapped SSE), so it never goes through the WorkBuddy path.
	if p := config.NormalizeProduct(req.Account.Product); p == config.ProductQwenWork || p == config.ProductQwenWorkIntl {
		return c.qwenChat(ctx, req, onEvent)
	}
	res, err := c.chatOnce(ctx, req, onEvent)
	// Automatic one-time fallback: if desensitize is on and upstream still hits 11128 before any output, fold system into user.
	if err != nil && req.Desensitize && !req.FoldSystem && Is11128Error(err) && !res.Started && ctx.Err() == nil {
		retryReq := req
		retryReq.FoldSystem = true
		if req.Trace != nil {
			req.Trace.RetryReason = "format"
		}
		return c.chatOnce(ctx, retryReq, onEvent)
	}
	return res, err
}

func (c *Client) chatOnce(ctx context.Context, req ChatRequest, onEvent func(StreamEvent)) (ChatResult, error) {
	started := time.Now()
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = "auto"
	}

	messages := prepareMessages(req.Messages, req.Account.Site, req.Desensitize, req.FoldSystem)
	if len(messages) == 0 {
		return ChatResult{}, fmt.Errorf("no valid messages")
	}

	body := map[string]any{
		"model":          model,
		"messages":       messages,
		"stream":         true,
		"stream_options": map[string]any{"include_usage": true},
	}
	if req.Temperature != nil {
		body["temperature"] = *req.Temperature
	}
	if req.TopP != nil {
		body["top_p"] = *req.TopP
	}
	if req.MaxTokens > 0 {
		body["max_tokens"] = req.MaxTokens
		body["max_completion_tokens"] = req.MaxTokens
	}
	if len(req.Tools) > 0 {
		body["tools"] = sanitizeTools(req.Tools)
	}
	if tc := normalizeToolChoice(req.ToolChoice); tc != nil {
		body["tool_choice"] = tc
	}
	if req.Stop != nil {
		body["stop"] = req.Stop
	}
	applyReasoning(body, req.ReasoningEffort, req.Reasoning, req.DefaultEffort)

	payload, err := json.Marshal(body)
	if err != nil {
		return ChatResult{}, err
	}

	endpoint := ResolveChatEndpoint(req.Account.Product, req.Account.Site)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return ChatResult{}, err
	}
	httpReq.Header = BuildHeaders(req.Account, endpoint, req.ConversationID)

	streamCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	if req.Trace != nil {
		req.Trace.Attempts++
	}
	resp, err := c.HTTP.Do(httpReq.WithContext(streamCtx))
	if err != nil {
		if IsClientCanceled(err) || ctx.Err() != nil {
			return ChatResult{}, fmt.Errorf("%w: %v", ErrClientCanceled, err)
		}
		return ChatResult{}, fmt.Errorf("upstream transport error (%s): %w", endpoint, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 512<<10))
		code, msg := parseResponseError(resp, raw)
		status := resp.StatusCode
		// 14018 = credits exhausted / 额度耗尽. Surface as 402 with an actionable message.
		if code == 14018 {
			status = http.StatusPaymentRequired
			msg = "额度已耗尽（credits exhausted）：请充值，或在 App 中切换到另一个渠道"
		}
		return ChatResult{}, &UpstreamError{
			Status:     status,
			Code:       code,
			Message:    msg,
			RetryAfter: resp.Header.Get("Retry-After"),
		}
	}

	return readChatSSE(idleReader{resp.Body, cancel, 3 * time.Minute}, model, started, onEvent)
}

func readChatSSE(r io.Reader, model string, started time.Time, onEvent func(StreamEvent)) (ChatResult, error) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64<<10), maxSSELineBytes)

	res := ChatResult{
		ID:    "chatcmpl-" + config.RandomHex(12),
		Model: model,
	}
	var textBuf strings.Builder
	var thinkBuf strings.Builder
	toolMap := map[int]*ToolCall{}
	var toolOrder []int
	done := false

	markFirst := func() {
		if !res.Started {
			res.Started = true
			res.FirstTokenMs = time.Since(started).Milliseconds()
		}
	}

	for scanner.Scan() {
		line := strings.TrimRight(scanner.Text(), "\r")
		if line == "" || strings.HasPrefix(line, ":") {
			continue
		}
		var data string
		if rest, ok := strings.CutPrefix(line, "data:"); ok {
			data = strings.TrimSpace(rest)
		} else if strings.HasPrefix(strings.TrimSpace(line), "{") {
			// Some upstream error responses come back as plain JSON without "data:" prefix.
			data = strings.TrimSpace(line)
		} else {
			continue
		}
		if data == "[DONE]" {
			done = true
			break
		}
		if data == "" {
			continue
		}

		var chunk map[string]any
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			return res, fmt.Errorf("invalid upstream SSE chunk: %w", err)
		}

		// Check upstream business error envelope inside HTTP 200 stream.
		if errObj, ok := chunk["error"].(map[string]any); ok {
			msg := firstNonEmpty(fmtString(errObj["message"]), fmtString(errObj["msg"]), "upstream stream error")
			code := int(asFloat(errObj["code"]))
			return res, &UpstreamError{Status: 502, Code: code, Message: msg}
		}
		if codeVal, hasCode := chunk["code"]; hasCode {
			if cNum := int(asFloat(codeVal)); cNum != 0 {
				msg := firstNonEmpty(fmtString(chunk["msg"]), fmtString(chunk["message"]), "upstream business error")
				return res, &UpstreamError{Status: 400, Code: cNum, Message: msg}
			}
		}

		if id := fmtString(chunk["id"]); id != "" {
			res.ID = id
		}
		if m := fmtString(chunk["model"]); m != "" {
			res.Model = m
		}

		if uMap, ok := chunk["usage"].(map[string]any); ok {
			u := parseUsage(uMap)
			if (u.Reported && !res.Usage.Reported) || u.PromptTokens > 0 || u.CompletionTokens > 0 || u.TotalTokens > 0 {
				res.Usage = u
				if onEvent != nil {
					onEvent(StreamEvent{Type: "usage", Usage: &u})
				}
			}
		}

		choices, _ := chunk["choices"].([]any)
		for _, rawChoice := range choices {
			ch, _ := rawChoice.(map[string]any)
			if ch == nil {
				continue
			}
			if fr := fmtString(ch["finish_reason"]); fr != "" {
				res.FinishReason = fr
			}
			delta, _ := ch["delta"].(map[string]any)
			if delta == nil {
				delta, _ = ch["message"].(map[string]any)
			}
			if delta == nil {
				continue
			}

			// Thinking / reasoning delta (handle both reasoning_content and reasoning).
			thinkDelta := ""
			if s, ok := delta["reasoning_content"].(string); ok && s != "" {
				thinkDelta = s
			} else if s, ok := delta["reasoning"].(string); ok && s != "" {
				thinkDelta = s
			}
			if thinkDelta != "" {
				markFirst()
				// Handle snapshot-style cumulative thinking vs true incremental delta.
				prev := thinkBuf.String()
				if len(prev) > 0 && len(thinkDelta) > len(prev) && strings.HasPrefix(thinkDelta, prev) {
					thinkDelta = thinkDelta[len(prev):]
				}
				if thinkDelta != "" {
					thinkBuf.WriteString(thinkDelta)
					if onEvent != nil {
						onEvent(StreamEvent{Type: "thinking", Thinking: thinkDelta})
					}
				}
			}

			// Text content delta.
			if content, ok := delta["content"].(string); ok && content != "" {
				markFirst()
				textBuf.WriteString(content)
				if onEvent != nil {
					onEvent(StreamEvent{Type: "text", Text: content})
				}
			}

			// Tool call deltas.
			if rawTCs, ok := delta["tool_calls"].([]any); ok {
				for pos, rawTC := range rawTCs {
					tcMap, _ := rawTC.(map[string]any)
					if tcMap == nil {
						continue
					}
					idx := pos
					if v, ok := tcMap["index"]; ok {
						idx = int(asFloat(v))
					}
					tc, exists := toolMap[idx]
					if !exists {
						markFirst()
						tc = &ToolCall{Index: idx, Type: "function"}
						toolMap[idx] = tc
						toolOrder = append(toolOrder, idx)
					}
					if id := fmtString(tcMap["id"]); id != "" {
						tc.ID = id
					}
					if tc.ID == "" {
						tc.ID = "call_" + config.RandomHex(8)
					}
					fn, _ := tcMap["function"].(map[string]any)
					nameDelta := ""
					argsDelta := ""
					if fn != nil {
						if n := fmtString(fn["name"]); n != "" {
							if tc.Name == "" {
								tc.Name = n
								nameDelta = n
							} else if !strings.HasPrefix(tc.Name, n) {
								tc.Name += n
								nameDelta = n
							}
						}
						if a, ok := fn["arguments"].(string); ok && a != "" {
							tc.Arguments += a
							argsDelta = a
						}
					}
					if nameDelta != "" || argsDelta != "" {
						markFirst()
						if onEvent != nil {
							onEvent(StreamEvent{
								Type:          "tool_delta",
								ToolIndex:     idx,
								ToolID:        tc.ID,
								ToolName:      nameDelta,
								ToolArgsDelta: argsDelta,
							})
						}
					}
				}
			}
		}
	}
	if err := scanner.Err(); err != nil {
		if IsClientCanceled(err) {
			return res, fmt.Errorf("%w: %v", ErrClientCanceled, err)
		}
		return res, fmt.Errorf("upstream SSE read error: %w", err)
	}

	if res.FinishReason == "" && (!done || !res.Started) {
		return res, ErrIncompleteStream
	}
	res.Content = textBuf.String()
	res.Reasoning = thinkBuf.String()
	for _, idx := range toolOrder {
		res.ToolCalls = append(res.ToolCalls, *toolMap[idx])
	}
	if res.FinishReason == "" {
		if len(res.ToolCalls) > 0 {
			res.FinishReason = "tool_calls"
		} else {
			res.FinishReason = "stop"
		}
	}
	res.TotalMs = time.Since(started).Milliseconds()
	if onEvent != nil {
		onEvent(StreamEvent{Type: "finish", FinishReason: res.FinishReason, Usage: &res.Usage})
	}
	return res, nil
}

func prepareMessages(in []map[string]any, site string, desensitize, foldSystem bool) []map[string]any {
	out := make([]map[string]any, 0, len(in)+1)
	for _, m := range in {
		if m == nil {
			continue
		}
		role := normalizeRole(fmtString(m["role"]))
		cp := shallowCopyMap(m)
		cp["role"] = role

		if desensitize && (role == "system" || role == "assistant") {
			if s, ok := cp["content"].(string); ok {
				cleaned, _ := StripBlockedIdentity(s, site)
				cp["content"] = cleaned
			} else if parts, ok := cp["content"].([]any); ok {
				newParts := make([]any, 0, len(parts))
				for _, p := range parts {
					pm, _ := p.(map[string]any)
					if pm != nil && fmtString(pm["type"]) == "text" {
						if txt, ok := pm["text"].(string); ok {
							cleaned, _ := StripBlockedIdentity(txt, site)
							pmCopy := shallowCopyMap(pm)
							pmCopy["text"] = cleaned
							newParts = append(newParts, pmCopy)
							continue
						}
					}
					newParts = append(newParts, p)
				}
				cp["content"] = newParts
			}
		}

		// Preserve historical reasoning_content only on assistant messages.
		if role != "assistant" {
			delete(cp, "reasoning_content")
		}
		out = append(out, cp)
	}

	if foldSystem {
		out = FoldSystemIntoFirstUser(out)
	}

	// Global endpoint requires the first message to be system.
	if config.NormalizeSite(site) == config.SiteGlobal && len(out) > 0 && normalizeRole(fmtString(out[0]["role"])) != "system" {
		prefixed := make([]map[string]any, 0, len(out)+1)
		prefixed = append(prefixed, map[string]any{
			"role":    "system",
			"content": canonicalSystemMessage,
		})
		out = append(prefixed, out...)
	}
	return out
}

func normalizeRole(r string) string {
	switch strings.ToLower(strings.TrimSpace(r)) {
	case "", "human":
		return "user"
	case "developer":
		return "system"
	case "ai":
		return "assistant"
	default:
		return strings.ToLower(strings.TrimSpace(r))
	}
}

func normalizeToolChoice(tc any) any {
	if tc == nil {
		return nil
	}
	switch v := tc.(type) {
	case string:
		s := strings.TrimSpace(v)
		if s == "" {
			return nil
		}
		return s
	case map[string]any:
		t := strings.ToLower(fmtString(v["type"]))
		switch t {
		case "none", "auto", "required":
			return t
		case "any":
			return "required"
		case "function", "tool":
			// CodeBuddy protocol_direct rejects object tool_choice with 11101.
			return "required"
		default:
			return "auto"
		}
	default:
		return nil
	}
}

func sanitizeTools(tools []any) []any {
	out := make([]any, 0, len(tools))
	for _, raw := range tools {
		tm, ok := raw.(map[string]any)
		if !ok || tm == nil {
			continue
		}
		cp := shallowCopyMap(tm)
		fn, ok := cp["function"].(map[string]any)
		if ok && fn != nil {
			fnCopy := shallowCopyMap(fn)
			if params, ok := fnCopy["parameters"].(map[string]any); ok {
				fnCopy["parameters"] = sanitizeJSONSchema(params)
			} else if fnCopy["parameters"] == nil {
				fnCopy["parameters"] = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			cp["function"] = fnCopy
		}
		out = append(out, cp)
	}
	return out
}

func sanitizeJSONSchema(schema map[string]any) map[string]any {
	if len(schema) == 0 {
		return map[string]any{"type": "object", "properties": map[string]any{}}
	}
	if _, hasType := schema["type"]; hasType {
		return schema
	}
	if _, hasProps := schema["properties"]; hasProps {
		cp := shallowCopyMap(schema)
		cp["type"] = "object"
		return cp
	}
	// Bare property map fallback -> wrap into standard object schema to prevent 11129.
	props := map[string]any{}
	var req []string
	for k, v := range schema {
		if strings.HasPrefix(k, "$") || strings.HasPrefix(k, "x-") {
			continue
		}
		if pm, ok := v.(map[string]any); ok {
			pmCopy := shallowCopyMap(pm)
			if b, ok := pmCopy["required"].(bool); ok {
				if b {
					req = append(req, k)
				}
				delete(pmCopy, "required")
			}
			props[k] = pmCopy
		}
	}
	res := map[string]any{"type": "object", "properties": props}
	if len(req) > 0 {
		res["required"] = req
	}
	return res
}

func applyReasoning(body map[string]any, effort string, reasoning map[string]any, defaultEffort string) {
	if reasoning != nil {
		body["reasoning"] = reasoning
		if effort == "" {
			if e, ok := reasoning["effort"].(string); ok {
				effort = e
			}
		}
	}
	if strings.TrimSpace(effort) == "" {
		effort = defaultEffort
	}
	effort = strings.ToLower(strings.TrimSpace(effort))
	switch effort {
	case "", "none", "off", "disabled":
		// Do not force reasoning when disabled/unspecified. Note: thinking-only
		// models (onlyReasoning) reject a request that omits reasoning_effort with
		// 11150, so callers should always resolve a default for them.
	case "minimal", "low":
		body["reasoning_effort"] = "low"
	case "medium":
		body["reasoning_effort"] = "medium"
	case "high", "xhigh":
		body["reasoning_effort"] = "high"
	case "max", "ultra":
		body["reasoning_effort"] = "max"
	default:
		body["reasoning_effort"] = "high"
	}
}

func parseUsage(m map[string]any) Usage {
	_, hasPrompt := m["prompt_tokens"]
	_, hasInput := m["input_tokens"]
	_, hasCompletion := m["completion_tokens"]
	_, hasOutput := m["output_tokens"]
	u := Usage{Reported: hasPrompt || hasInput || hasCompletion || hasOutput,
		PromptTokens:     int(asFloat(m["prompt_tokens"])),
		CompletionTokens: int(asFloat(m["completion_tokens"])),
		TotalTokens:      int(asFloat(m["total_tokens"])),
	}
	if u.PromptTokens == 0 {
		u.PromptTokens = int(asFloat(m["input_tokens"]))
	}
	if u.CompletionTokens == 0 {
		u.CompletionTokens = int(asFloat(m["output_tokens"]))
	}
	if u.TotalTokens == 0 {
		u.TotalTokens = u.PromptTokens + u.CompletionTokens
	}
	if pd, ok := m["prompt_tokens_details"].(map[string]any); ok {
		u.CachedTokens = int(asFloat(pd["cached_tokens"]))
	}
	if cd, ok := m["completion_tokens_details"].(map[string]any); ok {
		u.ReasoningTokens = int(asFloat(cd["reasoning_tokens"]))
	}
	return u
}

func parseResponseError(resp *http.Response, raw []byte) (int, string) {
	status := http.StatusBadGateway
	if resp != nil && resp.StatusCode > 0 {
		status = resp.StatusCode
	}
	code, msg := parseErrorPayload(raw, status)
	isHTML := strings.HasPrefix(strings.ToLower(strings.TrimSpace(msg)), "<")
	if resp != nil && (isHTML || (status == http.StatusUnauthorized && code == 0)) {
		if authMsg := parseWWWAuthenticate(resp.Header.Get("WWW-Authenticate")); authMsg != "" {
			return code, authMsg
		}
	}
	if isHTML {
		if txt := http.StatusText(status); txt != "" {
			return code, txt
		}
	}
	return code, msg
}

func parseWWWAuthenticate(header string) string {
	if strings.TrimSpace(header) == "" {
		return ""
	}
	extractAttr := func(key string) string {
		marker := key + `="`
		idx := strings.Index(strings.ToLower(header), marker)
		if idx < 0 {
			return ""
		}
		rest := header[idx+len(marker):]
		if end := strings.IndexByte(rest, '"'); end >= 0 {
			return strings.TrimSpace(rest[:end])
		}
		return ""
	}
	desc := extractAttr("error_description")
	errCode := extractAttr("error")
	if desc != "" && errCode != "" {
		return errCode + ": " + desc
	}
	return firstNonEmpty(desc, errCode)
}

func parseErrorPayload(raw []byte, status int) (int, string) {
	text := strings.TrimSpace(string(raw))
	if text == "" {
		return 0, http.StatusText(status)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err == nil {
		if code, msg := extractCodeMsg(m, 0); msg != "" || code != 0 {
			return code, msg
		}
	}
	if len(text) > 300 {
		text = text[:300] + "..."
	}
	return 0, text
}

// extractCodeMsg digs through nested envelopes such as
// {"error":{"data":{"code":14018,"msg":"..."}}} or {"data":{"code":...,"msg":...}}.
func extractCodeMsg(m map[string]any, depth int) (int, string) {
	if m == nil || depth > 3 {
		return 0, ""
	}
	code := int(asFloat(m["code"]))
	msg := firstNonEmpty(fmtString(m["msg"]), fmtString(m["message"]))
	if code != 0 && msg != "" {
		return code, msg
	}
	for _, key := range []string{"error", "data", "response"} {
		if nested, ok := m[key].(map[string]any); ok {
			if c, s := extractCodeMsg(nested, depth+1); c != 0 || s != "" {
				if code == 0 {
					code = c
				}
				if msg == "" {
					msg = s
				}
				if code != 0 && msg != "" {
					return code, msg
				}
			}
		}
	}
	if msg == "" {
		if e, ok := m["error"].(string); ok {
			msg = strings.TrimSpace(e)
		}
	}
	return code, msg
}

func extractTextContent(v any) string {
	switch c := v.(type) {
	case string:
		return c
	case []any:
		var parts []string
		for _, item := range c {
			if m, ok := item.(map[string]any); ok {
				if t := fmtString(m["text"]); t != "" {
					parts = append(parts, t)
				}
			}
		}
		return strings.Join(parts, "\n")
	default:
		return ""
	}
}

func randomUUIDUpper() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return strings.ToUpper(fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]))
}

func hostOf(raw string) string {
	u, err := url.Parse(raw)
	if err == nil && u.Host != "" {
		return u.Host
	}
	return ""
}

func fmtString(v any) string {
	if v == nil {
		return ""
	}
	s := strings.TrimSpace(fmt.Sprint(v))
	if s == "<nil>" {
		return ""
	}
	return s
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		v = strings.TrimSpace(v)
		if v != "" && v != "<nil>" {
			return v
		}
	}
	return ""
}

func asFloat(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case float32:
		return float64(x)
	case int:
		return float64(x)
	case int64:
		return float64(x)
	case json.Number:
		f, _ := x.Float64()
		return f
	case string:
		f, _ := strconv.ParseFloat(strings.TrimSpace(x), 64)
		return f
	default:
		return 0
	}
}
