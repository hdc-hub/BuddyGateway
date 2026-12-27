package auth

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"buddy-gateway/internal/config"
)

const (
	pluginAuthStatePath        = "/v2/plugin/auth/state"
	pluginAuthTokenPath        = "/v2/plugin/auth/token"
	pluginAuthTokenRefreshPath = "/v2/plugin/auth/token/refresh"
	sessionTTL                 = 15 * time.Minute
)

func PortalBaseURL(site string) string {
	if config.NormalizeSite(site) == config.SiteDomestic {
		return "https://www.codebuddy.cn"
	}
	return "https://www.codebuddy.ai"
}

type TokenData struct {
	BearerToken      string `json:"bearerToken"`
	RefreshToken     string `json:"refreshToken"`
	ExpiresIn        int64  `json:"expiresIn"`
	RefreshExpiresIn int64  `json:"refreshExpiresIn"`
	Domain           string `json:"domain"`
}

type OAuthSession struct {
	SessionID string `json:"sessionId"`
	Product   string `json:"product"`
	Site      string `json:"site"`
	Label     string `json:"label"`
	AuthState string `json:"authState"`
	AuthURL   string `json:"authUrl"`
	CreatedAt int64  `json:"createdAt"`
	ExpiresAt int64  `json:"expiresAt"`

	// qwenFlow is set for QwenWork device authorization, which needs the PKCE
	// verifier and machine id to poll. Never serialized to the UI.
	qwenFlow *qwenFlow `json:"-"`
}

type PollResult struct {
	Status  string          `json:"status"` // "pending" | "success" | "expired" | "error"
	Message string          `json:"message"`
	Token   *TokenData      `json:"-"`
	Account *config.Account `json:"-"`
}

type Client struct {
	HTTP *http.Client

	mu       sync.Mutex
	sessions map[string]OAuthSession
}

func NewClient(httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	return &Client{
		HTTP:     httpClient,
		sessions: map[string]OAuthSession{},
	}
}

func (c *Client) Start(ctx context.Context, product, site, label string) (OAuthSession, error) {
	product = config.NormalizeProduct(product)
	// Each product maps to exactly one site: WorkBuddy and QwenWork are
	// domestic, WorkBuddy AI is international. The site is no longer a user
	// choice, so any caller-supplied value is ignored to keep accounts consistent.
	site = config.DefaultSiteForProduct(product)

	now := time.Now()

	// QwenWork (domestic and international) uses a device authorization flow,
	// not the plugin OAuth.
	if product == config.ProductQwenWork || product == config.ProductQwenWorkIntl {
		flow, authURL, err := qwenStart(qwenSiteFor(product))
		if err != nil {
			return OAuthSession{}, err
		}
		sess := OAuthSession{
			SessionID: "oa_" + config.RandomHex(8),
			Product:   product,
			Site:      site,
			Label:     strings.TrimSpace(label),
			AuthURL:   authURL,
			CreatedAt: now.UnixMilli(),
			ExpiresAt: now.Add(qwenFlowTTL).UnixMilli(),
			qwenFlow:  &flow,
		}
		c.mu.Lock()
		c.pruneLocked(now.UnixMilli())
		c.sessions[sess.SessionID] = sess
		c.mu.Unlock()
		return sess, nil
	}

	baseURL := PortalBaseURL(site)
	nonce := config.RandomHex(8)
	authState, authURL, err := c.requestAuthState(ctx, baseURL, nonce)
	if err != nil {
		return OAuthSession{}, err
	}
	sess := OAuthSession{
		SessionID: "oa_" + config.RandomHex(8),
		Product:   product,
		Site:      site,
		Label:     strings.TrimSpace(label),
		AuthState: authState,
		AuthURL:   authURL,
		CreatedAt: now.UnixMilli(),
		ExpiresAt: now.Add(sessionTTL).UnixMilli(),
	}
	c.mu.Lock()
	c.pruneLocked(now.UnixMilli())
	c.sessions[sess.SessionID] = sess
	c.mu.Unlock()
	return sess, nil
}

func (c *Client) Poll(ctx context.Context, sessionID string) (PollResult, OAuthSession, error) {
	c.mu.Lock()
	sess, ok := c.sessions[sessionID]
	c.mu.Unlock()
	if !ok {
		return PollResult{Status: "expired", Message: "OAuth session not found or expired"}, OAuthSession{}, nil
	}
	if time.Now().UnixMilli() > sess.ExpiresAt {
		c.mu.Lock()
		delete(c.sessions, sessionID)
		c.mu.Unlock()
		return PollResult{Status: "expired", Message: "OAuth session expired, please restart login"}, sess, nil
	}

	// QwenWork device flow: poll the token endpoint with the PKCE verifier.
	if sess.qwenFlow != nil {
		payload, err := c.qwenPoll(ctx, *sess.qwenFlow, qwenSiteFor(sess.Product))
		if err != nil {
			return PollResult{Status: "pending", Message: "network retry: " + err.Error()}, sess, nil
		}
		if payload == nil {
			return PollResult{Status: "pending", Message: "waiting for browser login"}, sess, nil
		}
		tok := qwenTokenFromPayload(payload)
		if tok == nil || tok.BearerToken == "" {
			return PollResult{Status: "pending", Message: "waiting for browser login"}, sess, nil
		}
		acc := qwenAccountFromToken(tok, sess.qwenFlow.machineID, sess.Label, qwenSiteFor(sess.Product), sess.Product)
		c.mu.Lock()
		delete(c.sessions, sessionID)
		c.mu.Unlock()
		return PollResult{Status: "success", Message: "authenticated", Token: tok, Account: &acc}, sess, nil
	}

	baseURL := PortalBaseURL(sess.Site)
	endpoint := fmt.Sprintf("%s%s?state=%s", baseURL, pluginAuthTokenPath, url.QueryEscape(sess.AuthState))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return PollResult{}, sess, err
	}
	req.Header = buildPollHeaders(baseURL)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return PollResult{Status: "pending", Message: "network retry: " + err.Error()}, sess, nil
	}
	defer resp.Body.Close()
	payload, _ := readJSONMap(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return PollResult{Status: "error", Message: fmt.Sprintf("HTTP %d", resp.StatusCode)}, sess, nil
	}
	if isPending(payload) {
		msg := firstStr(fmt.Sprint(payload["msg"]), "waiting for browser login")
		return PollResult{Status: "pending", Message: msg}, sess, nil
	}
	tok := extractTokenData(payload)
	if tok != nil && tok.BearerToken != "" {
		acc := AccountFromToken(tok, sess.Product, sess.Site, sess.Label)
		c.mu.Lock()
		delete(c.sessions, sessionID)
		c.mu.Unlock()
		return PollResult{Status: "success", Message: "authenticated", Token: tok, Account: &acc}, sess, nil
	}
	msg := firstStr(fmt.Sprint(payload["msg"]), fmt.Sprint(payload["message"]), fmt.Sprintf("unknown auth status (code=%v)", payload["code"]))
	return PollResult{Status: "pending", Message: msg}, sess, nil
}

func (c *Client) Refresh(ctx context.Context, acc config.Account) (*TokenData, error) {
	refreshToken := strings.TrimSpace(acc.RefreshToken)
	if refreshToken == "" {
		return nil, fmt.Errorf("account %s has no refresh token", acc.ID)
	}
	if p := config.NormalizeProduct(acc.Product); p == config.ProductQwenWork || p == config.ProductQwenWorkIntl {
		return c.qwenRefresh(ctx, acc)
	}
	baseURL := PortalBaseURL(acc.Site)
	endpoint := baseURL + pluginAuthTokenRefreshPath
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader([]byte("{}")))
	if err != nil {
		return nil, err
	}
	req.Header = buildRefreshHeaders(endpoint, acc.BearerToken, refreshToken)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	payload, _ := readJSONMap(resp.Body)
	tok := extractTokenData(payload)
	code, _ := payload["code"].(float64)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || (tok == nil && code != 0) {
		msg := firstStr(fmt.Sprint(payload["error_description"]), fmt.Sprint(payload["error"]), fmt.Sprint(payload["msg"]), fmt.Sprint(payload["message"]), fmt.Sprintf("HTTP %d", resp.StatusCode))
		return nil, fmt.Errorf("token refresh failed (%d): %s", resp.StatusCode, truncate(msg, 200))
	}
	if tok == nil || tok.BearerToken == "" {
		return nil, fmt.Errorf("token refresh returned empty access token")
	}
	if tok.RefreshToken == "" {
		tok.RefreshToken = refreshToken
	}
	return tok, nil
}

func ShouldRefresh(acc config.Account, window time.Duration, now time.Time) bool {
	if strings.TrimSpace(acc.RefreshToken) == "" {
		return false
	}
	exp := acc.TokenExpiresAt
	if exp <= 0 {
		if claims := DecodeJWT(acc.BearerToken); claims != nil {
			if e, ok := asInt64(claims["exp"]); ok && e > 0 {
				exp = e * 1000
			}
		}
	}
	if exp <= 0 {
		return false
	}
	return time.UnixMilli(exp).Sub(now) <= window
}

func AccountFromToken(tok *TokenData, product, site, label string) config.Account {
	claims := DecodeJWT(tok.BearerToken)
	email := cleanStr(claims["email"])
	preferred := cleanStr(claims["preferred_username"])
	sub := cleanStr(claims["sub"])
	name := firstStr(cleanStr(claims["name"]), cleanStr(claims["nickname"]), preferred, email, sub)
	userID := firstStr(email, preferred, sub)
	nowMs := time.Now().UnixMilli()
	var expMs int64
	if tok.ExpiresIn > 0 {
		expMs = nowMs + tok.ExpiresIn*1000
	} else if e, ok := asInt64(claims["exp"]); ok && e > 0 {
		expMs = e * 1000
	}
	product = config.NormalizeProduct(product)
	site = config.NormalizeSite(site)
	defaultLabel := "WorkBuddy AI"
	if product == config.ProductWorkBuddy {
		defaultLabel = "WorkBuddy"
	}
	return config.Account{
		Label:          firstStr(label, name, userID, defaultLabel),
		Product:        product,
		Site:           site,
		Enabled:        true,
		UserID:         userID,
		UserName:       name,
		Email:          email,
		Domain:         strings.TrimSpace(tok.Domain),
		BearerToken:    strings.TrimSpace(tok.BearerToken),
		RefreshToken:   strings.TrimSpace(tok.RefreshToken),
		TokenExpiresAt: expMs,
		CreatedAt:      nowMs,
		UpdatedAt:      nowMs,
		ModelCooldowns: map[string]int64{},
	}
}

func (c *Client) requestAuthState(ctx context.Context, baseURL, nonce string) (string, string, error) {
	endpoint := fmt.Sprintf("%s%s?platform=CLI&nonce=%s", baseURL, pluginAuthStatePath, nonce)
	body, _ := json.Marshal(map[string]string{"nonce": nonce})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return "", "", err
	}
	req.Header = buildStartHeaders(baseURL)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	payload, _ := readJSONMap(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		raw, _ := json.Marshal(payload)
		return "", "", fmt.Errorf("auth/state failed (%d): %s", resp.StatusCode, truncate(string(raw), 200))
	}
	code, _ := payload["code"].(float64)
	data, _ := payload["data"].(map[string]any)
	if int(code) != 0 || data == nil {
		msg := firstStr(fmt.Sprint(payload["msg"]), fmt.Sprintf("auth/state error (code=%v)", payload["code"]))
		return "", "", fmt.Errorf("%s", msg)
	}
	authState := cleanStr(data["state"])
	authURL := cleanStr(data["authUrl"])
	if authState == "" || authURL == "" {
		return "", "", fmt.Errorf("auth/state returned empty state or authUrl")
	}
	return authState, authURL, nil
}

func (c *Client) pruneLocked(nowMs int64) {
	for id, s := range c.sessions {
		if nowMs > s.ExpiresAt {
			delete(c.sessions, id)
		}
	}
}

func DecodeJWT(token string) map[string]any {
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) < 2 {
		return map[string]any{}
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		p := parts[1]
		switch len(p) % 4 {
		case 2:
			p += "=="
		case 3:
			p += "="
		}
		raw, err = base64.URLEncoding.DecodeString(p)
		if err != nil {
			return map[string]any{}
		}
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return map[string]any{}
	}
	return out
}

func buildStartHeaders(baseURL string) http.Header {
	h := http.Header{}
	h.Set("Accept", "application/json, text/plain, */*")
	h.Set("Content-Type", "application/json")
	h.Set("Cache-Control", "no-cache")
	h.Set("Pragma", "no-cache")
	h.Set("X-Requested-With", "XMLHttpRequest")
	h.Set("X-Domain", hostOf(baseURL))
	h.Set("X-No-Authorization", "true")
	h.Set("X-No-User-Id", "true")
	h.Set("X-No-Enterprise-Id", "true")
	h.Set("X-No-Department-Info", "true")
	h.Set("User-Agent", "CLI/1.0.8 CodeBuddy/1.0.8")
	h.Set("X-Product", "SaaS")
	h.Set("X-Request-Id", config.RandomHex(16))
	return h
}

func buildPollHeaders(baseURL string) http.Header {
	reqID := config.RandomHex(16)
	spanID := config.RandomHex(4)
	h := http.Header{}
	h.Set("Accept", "application/json, text/plain, */*")
	h.Set("Cache-Control", "no-cache")
	h.Set("Pragma", "no-cache")
	h.Set("X-Requested-With", "XMLHttpRequest")
	h.Set("X-Request-Id", reqID)
	h.Set("b3", fmt.Sprintf("%s-%s-1-", reqID, spanID))
	h.Set("X-B3-Traceid", reqID)
	h.Set("X-B3-Parentspanid", "")
	h.Set("X-B3-Spanid", spanID)
	h.Set("X-B3-Sampled", "1")
	h.Set("X-No-Authorization", "true")
	h.Set("X-No-User-Id", "true")
	h.Set("X-No-Enterprise-Id", "true")
	h.Set("X-No-Department-Info", "true")
	h.Set("X-Domain", hostOf(baseURL))
	h.Set("User-Agent", "CLI/1.0.8 CodeBuddy/1.0.8")
	h.Set("X-Product", "SaaS")
	return h
}

func buildRefreshHeaders(endpoint, accessToken, refreshToken string) http.Header {
	reqID := config.RandomHex(16)
	spanID := config.RandomHex(4)
	h := http.Header{}
	h.Set("Accept", "application/json, text/plain, */*")
	h.Set("Content-Type", "application/json")
	h.Set("Cache-Control", "no-cache")
	h.Set("Pragma", "no-cache")
	h.Set("X-Requested-With", "XMLHttpRequest")
	h.Set("X-Request-Id", reqID)
	h.Set("b3", fmt.Sprintf("%s-%s-1-", reqID, spanID))
	h.Set("X-B3-Traceid", reqID)
	h.Set("X-B3-Parentspanid", "")
	h.Set("X-B3-Spanid", spanID)
	h.Set("X-B3-Sampled", "1")
	h.Set("X-Domain", hostOf(endpoint))
	h.Set("X-Refresh-Token", refreshToken)
	h.Set("X-Auth-Refresh-Source", "plugin")
	h.Set("User-Agent", "CLI/1.0.8 CodeBuddy/1.0.8")
	h.Set("X-Product", "SaaS")
	if t := strings.TrimSpace(accessToken); t != "" {
		h.Set("Authorization", "Bearer "+t)
	}
	return h
}

func extractTokenData(payload map[string]any) *TokenData {
	data, _ := payload["data"].(map[string]any)
	if data == nil {
		data = payload
	}
	access := firstStr(
		cleanStr(data["accessToken"]),
		cleanStr(data["access_token"]),
		cleanStr(data["token"]),
		cleanStr(payload["accessToken"]),
		cleanStr(payload["access_token"]),
		findJWTDeep(payload, 0),
	)
	if access == "" {
		return nil
	}
	return &TokenData{
		BearerToken:      access,
		RefreshToken:     firstStr(cleanStr(data["refreshToken"]), cleanStr(data["refresh_token"]), cleanStr(payload["refreshToken"]), cleanStr(payload["refresh_token"])),
		ExpiresIn:        firstInt64(data["expiresIn"], data["expires_in"]),
		RefreshExpiresIn: firstInt64(data["refreshExpiresIn"], data["refresh_expires_in"]),
		Domain:           cleanStr(data["domain"]),
	}
}

func findJWTDeep(v any, depth int) string {
	if depth > 6 || v == nil {
		return ""
	}
	switch x := v.(type) {
	case string:
		s := strings.TrimSpace(x)
		if strings.HasPrefix(s, "eyJ") && strings.Count(s, ".") >= 2 {
			return s
		}
	case map[string]any:
		for _, k := range []string{"accessToken", "access_token", "bearerToken", "token"} {
			if found := findJWTDeep(x[k], depth+1); found != "" {
				return found
			}
		}
		for _, nested := range x {
			if found := findJWTDeep(nested, depth+1); found != "" {
				return found
			}
		}
	}
	return ""
}

func isPending(payload map[string]any) bool {
	code, _ := payload["code"].(float64)
	msg := strings.ToLower(firstStr(cleanStr(payload["msg"]), cleanStr(payload["message"])))
	return int(code) == 11217 || (strings.Contains(msg, "login") && strings.Contains(msg, "ing")) || strings.Contains(msg, "waiting")
}

func readJSONMap(r io.Reader) (map[string]any, error) {
	raw, err := io.ReadAll(io.LimitReader(r, 2<<20))
	if err != nil {
		return map[string]any{}, err
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return map[string]any{}, nil
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return map[string]any{"raw": string(raw)}, nil
	}
	return out, nil
}

func hostOf(raw string) string {
	u, err := url.Parse(raw)
	if err == nil && u.Host != "" {
		return u.Host
	}
	return raw
}

func cleanStr(v any) string {
	if v == nil {
		return ""
	}
	s := strings.TrimSpace(fmt.Sprint(v))
	if s == "<nil>" {
		return ""
	}
	return s
}

func firstStr(vals ...string) string {
	for _, v := range vals {
		v = strings.TrimSpace(v)
		if v != "" && v != "<nil>" {
			return v
		}
	}
	return ""
}

func asInt64(v any) (int64, bool) {
	switch x := v.(type) {
	case float64:
		return int64(x), true
	case int64:
		return x, true
	case int:
		return int64(x), true
	case json.Number:
		n, err := x.Int64()
		return n, err == nil
	default:
		return 0, false
	}
}

func firstInt64(vals ...any) int64 {
	for _, v := range vals {
		if n, ok := asInt64(v); ok && n > 0 {
			return n
		}
	}
	return 0
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "..."
}
