package upstream

import (
	"bufio"
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"buddy-gateway/internal/config"
)

// ---------------------------------------------------------------------------
// QwenWork (千问办公) upstream
//
// QwenWork differs from WorkBuddy in three ways:
//   1. every request must carry a "Cosy" signature (no plain bearer auth);
//   2. responses are double-wrapped SSE: data:{"body":"<inner chunk>"}
//   3. the tier is selected by the X-Model-Key header, and the body must
//      contain business.product or the gateway answers 503.
//
// The signature is the legacy MD5 chain, which upstream still accepts, so no
// WebAssembly component is needed.
// ---------------------------------------------------------------------------

const (
	qwenGateway     = "https://gateway.qwenwork.cn"
	qwenGatewayIntl = "https://gateway.qwenwork.ai"
	qwenInferPath   = "/algo/api/v2/service/pro/sse/agent_chat_generation"
	qwenVersion     = "2.1.0"
	qwenRelease     = "2.1.0-26111315"
	qwenVersionIntl = "1.2.1"
	qwenReleaseIntl = "1.2.1-26092107"

	// Public key extracted from the official client; used to wrap the
	// per-request AES key that protects the user info blob.
	qwenRSAPublicKey = `-----BEGIN PUBLIC KEY-----
MIGfMA0GCSqGSIb3DQEBAQUAA4GNADCBiQKBgQDA8iMH5c02LilrsERw9t6Pv5Nc
4k6Pz1EaDicBMpdpxKduSZu5OANqUq8er4GM95omAGIOPOh+Nx0spthYA2BqGz+l
6HRkPJ7S236FZz73In/KVuLnwI8JJ2CbuJap8kvheCCZpmAWpb/cPx/3Vr/J6I17
XcW+ML9FoCI6AOvOzwIDAQAB
-----END PUBLIC KEY-----`

	// qwenMaxTokens is the hard ceiling the upstream enforces.
	qwenMaxTokens = config.QwenMaxOutputTokens
)

// qwenGatewayOverride / qwenDomesticGatewayOverride, when non-empty, replace
// the site gateways. Only used by tests to point at an httptest server.
var (
	qwenGatewayOverride         string
	qwenDomesticGatewayOverride string
)

// qwenGatewayFor returns the upstream gateway for a QwenWork product.
func qwenGatewayFor(product string) string {
	if config.NormalizeProduct(product) == config.ProductQwenWorkIntl {
		if qwenGatewayOverride != "" {
			return qwenGatewayOverride
		}
		return qwenGatewayIntl
	}
	if qwenDomesticGatewayOverride != "" {
		return qwenDomesticGatewayOverride
	}
	return qwenGateway
}

// qwenClientVersions returns the desktop version headers for a QwenWork site.
// Both sites accept the current QwenWork desktop version (verified against the
// international gateway with an unsigned/signed anonymous request); the
// international client uses a different brand version string in some builds,
// so keep the existing domestic version unless end-to-end tests show it is
// required.
func qwenClientVersions(_ string) (version, release string) {
	return qwenVersion, qwenRelease
}

var qwenRSAKey *rsa.PublicKey

func qwenPublicKey() (*rsa.PublicKey, error) {
	if qwenRSAKey != nil {
		return qwenRSAKey, nil
	}
	block, _ := pem.Decode([]byte(qwenRSAPublicKey))
	if block == nil {
		return nil, fmt.Errorf("qwenwork: invalid embedded RSA public key")
	}
	pub, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("qwenwork: parse RSA public key: %w", err)
	}
	rk, ok := pub.(*rsa.PublicKey)
	if !ok {
		return nil, fmt.Errorf("qwenwork: embedded key is not RSA")
	}
	qwenRSAKey = rk
	return rk, nil
}

// qwenSignMaterial is the per-request identity material: a random 16-byte AES
// key, its RSA-wrapped form (Cosy-Key) and the encrypted user info blob.
type qwenSignMaterial struct {
	cosyKey string
	info    string
	uid     string
}

func qwenAESEncrypt(plaintext, key string) (string, error) {
	block, err := aes.NewCipher([]byte(key))
	if err != nil {
		return "", err
	}
	iv := []byte(key)[:aes.BlockSize]
	data := []byte(plaintext)
	// PKCS#7 padding
	pad := aes.BlockSize - len(data)%aes.BlockSize
	data = append(data, bytes.Repeat([]byte{byte(pad)}, pad)...)
	out := make([]byte, len(data))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(out, data)
	return base64.StdEncoding.EncodeToString(out), nil
}

func qwenRandomKey() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func qwenBuildMaterial(acc config.Account) (*qwenSignMaterial, error) {
	key, err := qwenRandomKey()
	if err != nil {
		return nil, err
	}
	userInfo := map[string]any{
		"uid":                  acc.UserID,
		"aid":                  "",
		"name":                 acc.UserName,
		"email":                acc.Email,
		"security_oauth_token": acc.BearerToken,
	}
	raw, err := json.Marshal(userInfo)
	if err != nil {
		return nil, err
	}
	info, err := qwenAESEncrypt(string(raw), key)
	if err != nil {
		return nil, err
	}
	pub, err := qwenPublicKey()
	if err != nil {
		return nil, err
	}
	wrapped, err := rsa.EncryptPKCS1v15(rand.Reader, pub, []byte(key))
	if err != nil {
		return nil, err
	}
	return &qwenSignMaterial{
		cosyKey: base64.StdEncoding.EncodeToString(wrapped),
		info:    info,
		uid:     acc.UserID,
	}, nil
}

// qwenAuthHeaders builds the Authorization + Cosy-* headers. The signature is
// md5(o + "\n" + cosyKey + "\n" + ts + "\n" + body + "\n" + path).
func qwenAuthHeaders(m *qwenSignMaterial, body, path string, ts int64, requestID string) map[string]string {
	header := map[string]any{
		"version":     "v1",
		"requestId":   requestID,
		"info":        m.info,
		"cosyVersion": "1.0.0",
		"ideVersion":  "1.0.0",
	}
	hj, _ := json.Marshal(header)
	o := base64.StdEncoding.EncodeToString(hj)

	p := path
	if i := strings.Index(p, "?"); i > 0 {
		p = p[:i]
	}
	p = strings.TrimPrefix(p, "/algo")

	signStr := o + "\n" + m.cosyKey + "\n" + fmt.Sprint(ts) + "\n" + body + "\n" + p
	sum := md5.Sum([]byte(signStr))
	return map[string]string{
		"Authorization": "Bearer COSY." + o + "." + hex.EncodeToString(sum[:]),
		"Cosy-Key":      m.cosyKey,
		"Cosy-Date":     fmt.Sprint(ts),
		"Cosy-User":     m.uid,
	}
}

// qwenAccountModel looks a model up in the account's cached catalog.
func qwenAccountModel(acc config.Account, model string) (config.ModelInfo, bool) {
	for _, m := range acc.Models {
		if strings.EqualFold(m.ID, model) || strings.EqualFold(m.UpstreamID, model) {
			return m, true
		}
	}
	return config.ModelInfo{}, false
}

// qwenBuildBody converts a protocol-neutral ChatRequest into the QwenWork wire
// format. business.product is mandatory: without it the gateway returns 503.
func qwenBuildBody(req ChatRequest, model, requestID, sessionID string, reasoning bool) (map[string]any, error) {
	messages := req.Messages
	if len(messages) == 0 {
		return nil, fmt.Errorf("qwenwork: no messages")
	}

	maxTok := req.MaxTokens
	if maxTok <= 0 {
		maxTok = 8192
	}
	if maxTok > qwenMaxTokens {
		maxTok = qwenMaxTokens
	}

	params := map[string]any{"max_tokens": maxTok}
	if req.Temperature != nil {
		params["temperature"] = *req.Temperature
	}
	if req.TopP != nil {
		params["top_p"] = *req.TopP
	}
	if req.Stop != nil {
		params["stop"] = req.Stop
	}
	if tc := normalizeToolChoice(req.ToolChoice); tc != nil {
		params["tool_choice"] = tc
	}

	body := map[string]any{
		"request_id":   requestID,
		"session_id":   sessionID,
		"version":      "3",
		"agent_id":     "agent_common",
		"task_id":      "common",
		"stream":       true,
		"chat_task":    "FREE_INPUT",
		"session_type": "qoder_work",
		"is_reply":     true,
		"is_retry":     false,
		"source":       1,
		"model_config": map[string]any{
			"key":              model,
			"display_name":     model,
			"model":            "",
			"format":           "openai",
			"is_vl":            true,
			"is_reasoning":     reasoning,
			"api_key":          "",
			"url":              "",
			"source":           "system",
			"max_input_tokens": 131072,
		},
		"messages":   messages,
		"parameters": params,
		"business": map[string]any{
			"product": "qoder_work",
			"type":    "agent",
			"version": "1",
		},
	}
	if len(req.Tools) > 0 {
		body["tools"] = sanitizeTools(req.Tools)
	}
	if tc := normalizeToolChoice(req.ToolChoice); tc != nil {
		body["tool_choice"] = tc
	}
	return body, nil
}

// qwenEnvelope unwraps the double SSE layer: data:{"body":"<inner JSON>"}.
func qwenEnvelope(raw string) (map[string]any, bool) {
	chunk, ok, _ := qwenStreamEnvelope(raw)
	return chunk, ok
}

func qwenStreamEnvelope(raw string) (chunk map[string]any, ok, done bool) {
	raw = strings.TrimSpace(raw)
	if raw == "[DONE]" {
		return nil, false, true
	}
	if raw == "" {
		return nil, false, false
	}
	var value any
	if err := json.Unmarshal([]byte(raw), &value); err != nil {
		return nil, false, false
	}
	for depth := 0; depth < 6; depth++ {
		m, ok := value.(map[string]any)
		if !ok {
			return nil, false, false
		}
		inner, has := m["body"]
		if !has {
			// Reached the real chunk.
			if len(m) == 0 {
				return nil, false, false
			}
			return m, true, false
		}
		switch v := inner.(type) {
		case string:
			if strings.TrimSpace(v) == "[DONE]" {
				return nil, false, true
			}
			if strings.TrimSpace(v) == "" {
				return nil, false, false
			}
			var next any
			if err := json.Unmarshal([]byte(v), &next); err != nil {
				return nil, false, false
			}
			value = next
		case map[string]any:
			value = v
		default:
			return nil, false, false
		}
	}
	return nil, false, false
}

// qwenChat performs one QwenWork inference and streams events to onEvent.
func (c *Client) qwenChat(ctx context.Context, req ChatRequest, onEvent func(StreamEvent)) (ChatResult, error) {
	started := time.Now()
	// req.Model is the public ID; the upstream needs the real tier key.
	model := qwenResolveTierForProduct(req.Account.Product, req.Model)

	requestID := config.RandomHex(16)
	sessionID := config.RandomHex(16)
	// The upstream `is_reasoning` flag stays driven by the request's
	// reasoning_effort (same as the domestic path); the catalog's
	// supportsReasoning only drives the UI capability badge.
	reasoning := !strings.EqualFold(strings.TrimSpace(req.ReasoningEffort), "none") &&
		!strings.EqualFold(strings.TrimSpace(req.ReasoningEffort), "off")
	modelCtx := 0
	modelVL := true
	if m, ok := qwenAccountModel(req.Account, model); ok {
		modelCtx = m.MaxInputTokens
		modelVL = m.SupportsImages
		// The international site reports is_reasoning=false for its tiers and
		// expects thinking to be selected by is_reasoning in model_config; keep
		// the request-driven value there so explicit reasoning_effort=high still
		// reaches upstream. Only override when the caller did not ask.
		if config.NormalizeProduct(req.Account.Product) == config.ProductQwenWork && !m.SupportsReasoning {
			reasoning = false
		}
	}

	body, err := qwenBuildBody(req, model, requestID, sessionID, reasoning)
	if err == nil {
		if mc, ok := body["model_config"].(map[string]any); ok {
			if modelCtx > 0 {
				mc["max_input_tokens"] = modelCtx
			}
			mc["is_vl"] = modelVL
		}
	}
	if err != nil {
		return ChatResult{}, err
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return ChatResult{}, err
	}

	mat, err := qwenBuildMaterial(req.Account)
	if err != nil {
		return ChatResult{}, fmt.Errorf("qwenwork sign: %w", err)
	}
	ts := time.Now().Unix()
	auth := qwenAuthHeaders(mat, string(payload), qwenInferPath, ts, requestID)

	version, release := qwenClientVersions(req.Account.Product)
	target := qwenGatewayFor(req.Account.Product) + qwenInferPath + "?FetchKeys=llm_model_result&AgentId=agent_common"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(payload))
	if err != nil {
		return ChatResult{}, err
	}
	for k, v := range auth {
		httpReq.Header.Set(k, v)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	httpReq.Header.Set("User-Agent", "QwenWork/"+version)
	httpReq.Header.Set("X-QwenWork-Version", version)
	httpReq.Header.Set("X-QwenWork-Release-Version", release)
	httpReq.Header.Set("X-QwenWork-Channel", "stable")
	httpReq.Header.Set("X-Model-Key", model)
	httpReq.Header.Set("X-Model-Source", "system")
	httpReq.Header.Set("X-Request-Id", requestID)
	httpReq.Header.Set("Cosy-Version", qwenVersion)
	httpReq.Header.Set("Cosy-ClientType", "6")
	httpReq.Header.Set("Cosy-Business-Product", "qoder_work")
	httpReq.Header.Set("Cosy-Business-Type", "agent")
	httpReq.Header.Set("Cosy-Scene", "qwork")
	httpReq.Header.Set("Login-Version", "v2")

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
		return ChatResult{}, fmt.Errorf("upstream transport error (%s): %w", target, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
		code, msg := parseResponseError(resp, raw)
		return ChatResult{}, &UpstreamError{Status: resp.StatusCode, Code: code, Message: msg}
	}

	return c.qwenReadStream(idleReader{resp.Body, cancel, 3 * time.Minute}, model, started, onEvent)
}

// qwenReadStream consumes the double-wrapped SSE body and assembles the result.
func (c *Client) qwenReadStream(body io.Reader, model string, started time.Time, onEvent func(StreamEvent)) (ChatResult, error) {
	res := ChatResult{Model: model}
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 0, 64<<10), 8<<20)

	var contentBuf strings.Builder
	var thinkBuf strings.Builder
	toolByIndex := map[int]*ToolCall{}
	var toolOrder []int
	done := false

	markFirst := func() {
		if !res.Started {
			res.Started = true
			res.FirstTokenMs = time.Since(started).Milliseconds()
		}
	}

	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		raw := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		chunk, ok, terminal := qwenStreamEnvelope(raw)
		if terminal {
			done = true
			break
		}
		if !ok {
			continue
		}
		if problem := qwenStreamError(chunk); problem != nil {
			return res, problem
		}
		if id, ok := chunk["id"].(string); ok && res.ID == "" {
			res.ID = id
		}
		if u, ok := chunk["usage"].(map[string]any); ok {
			parsed := parseUsage(u)
			if (parsed.Reported && !res.Usage.Reported) || parsed.PromptTokens > 0 || parsed.CompletionTokens > 0 || parsed.TotalTokens > 0 {
				res.Usage = parsed
				if onEvent != nil {
					uCopy := res.Usage
					onEvent(StreamEvent{Type: "usage", Usage: &uCopy})
				}
			}
		}
		choices, _ := chunk["choices"].([]any)
		for _, ci := range choices {
			cm, ok := ci.(map[string]any)
			if !ok {
				continue
			}
			delta, ok := cm["delta"].(map[string]any)
			if !ok {
				delta, _ = cm["message"].(map[string]any)
			}
			if delta != nil {
				if think, ok := delta["reasoning_content"].(string); ok && think != "" {
					markFirst()
					prev := thinkBuf.String()
					if len(prev) > 0 && len(think) > len(prev) && strings.HasPrefix(think, prev) {
						think = think[len(prev):]
					}
					if think != "" {
						thinkBuf.WriteString(think)
						if onEvent != nil {
							onEvent(StreamEvent{Type: "thinking", Thinking: think})
						}
					}
				}
				if txt, ok := delta["content"].(string); ok && txt != "" {
					markFirst()
					contentBuf.WriteString(txt)
					if onEvent != nil {
						onEvent(StreamEvent{Type: "text", Text: txt})
					}
				}
				if calls, ok := delta["tool_calls"].([]any); ok {
					for pos, tc := range calls {
						tm, ok := tc.(map[string]any)
						if !ok {
							continue
						}
						idx := pos
						if v, hasIdx := tm["index"]; hasIdx {
							idx = int(asFloat(v))
						}
						entry, exists := toolByIndex[idx]
						if !exists {
							markFirst()
							entry = &ToolCall{Index: idx, Type: "function"}
							toolByIndex[idx] = entry
							toolOrder = append(toolOrder, idx)
						}
						if id, ok := tm["id"].(string); ok && id != "" {
							entry.ID = id
						}
						if entry.ID == "" {
							entry.ID = "call_" + config.RandomHex(8)
						}
						nameDelta := ""
						argsDelta := ""
						if fn, ok := tm["function"].(map[string]any); ok {
							if name, ok := fn["name"].(string); ok && name != "" {
								if entry.Name == "" {
									entry.Name = name
									nameDelta = name
								} else if !strings.HasPrefix(entry.Name, name) {
									entry.Name += name
									nameDelta = name
								}
							}
							if args, ok := fn["arguments"].(string); ok && args != "" {
								entry.Arguments += args
								argsDelta = args
							}
						}
						if nameDelta != "" || argsDelta != "" {
							markFirst()
							if onEvent != nil {
								onEvent(StreamEvent{
									Type:          "tool_delta",
									ToolIndex:     idx,
									ToolID:        entry.ID,
									ToolName:      nameDelta,
									ToolArgsDelta: argsDelta,
								})
							}
						}
					}
				}
			}
			if fr, ok := cm["finish_reason"].(string); ok && fr != "" && fr != "null" {
				res.FinishReason = fr

			}
		}
	}
	if err := scanner.Err(); err != nil {
		if IsClientCanceled(err) {
			return res, fmt.Errorf("%w: %v", ErrClientCanceled, err)
		}
		return res, fmt.Errorf("qwenwork stream read: %w", err)
	}

	if res.FinishReason == "" && (!done || !res.Started) {
		return res, ErrIncompleteStream
	}
	res.Content = contentBuf.String()
	res.Reasoning = thinkBuf.String()
	for _, idx := range toolOrder {
		res.ToolCalls = append(res.ToolCalls, *toolByIndex[idx])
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
		uCopy := res.Usage
		onEvent(StreamEvent{Type: "finish", FinishReason: res.FinishReason, Usage: &uCopy})
	}
	return res, nil
}

// qwenChunkError extracts an in-stream error payload, if any.
func qwenChunkError(chunk map[string]any) string {
	if errObj, ok := chunk["error"].(map[string]any); ok {
		if msg, ok := errObj["message"].(string); ok && msg != "" {
			return msg
		}
		if msg, ok := errObj["msg"].(string); ok && msg != "" {
			return msg
		}
	}
	if code, ok := chunk["code"].(string); ok && code != "" && code != "0" {
		if msg, ok := chunk["message"].(string); ok && msg != "" {
			return fmt.Sprintf("%s: %s", code, msg)
		}
	}
	return ""
}

// Preserve explicit rejections in SSE. Unknown failures must not trigger retries.
func qwenStreamError(chunk map[string]any) *UpstreamError {
	msg := qwenChunkError(chunk)
	obj := chunk
	if nested, ok := chunk["error"].(map[string]any); ok {
		obj = nested
	}
	code := int(asFloat(obj["code"]))
	if code == 0 {
		code = int(asFloat(chunk["code"]))
	}
	if value, ok := chunk["error"]; ok && value != nil && msg == "" {
		msg = "upstream stream error"
	}
	if msg == "" && code == 0 {
		return nil
	}
	if msg == "" {
		msg, _ = obj["message"].(string)
	}
	if msg == "" {
		msg = "upstream stream error"
	}
	status := http.StatusBadGateway
	switch code {
	case 429, 6004:
		status = 429
	case 402, 14018:
		status = 402
	case 403, 11158:
		status = 403
	case 401, 503:
		status = code
	default:
		switch strings.ToLower(fmt.Sprint(obj["code"])) {
		case "rate_limit_exceeded", "rate_limited":
			status = 429
		case "insufficient_quota", "credits_exhausted":
			status = 402
		}
	}
	return &UpstreamError{Status: status, Code: code, Message: msg}
}
