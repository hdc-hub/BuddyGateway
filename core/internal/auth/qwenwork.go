package auth

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"buddy-gateway/internal/config"
)

// ---------------------------------------------------------------------------
// QwenWork device authorization
//
// QwenWork does not use the WorkBuddy plugin OAuth. It uses an RFC-8628-style
// device flow with PKCE (S256): the user opens a URL, picks an account, and the
// gateway polls until the tokens appear.
// ---------------------------------------------------------------------------

const (
	qwenGateway       = "https://gateway.qwenwork.cn"
	qwenClientID      = "e883ade2-e6e3-4d6d-adf7-f92ceff5fdcb"
	qwenRedirectURI   = "qwenwork-cn://"
	qwenDevicePage    = "/device/selectAccounts"
	qwenPollPath      = "/api/v1/deviceToken/poll"
	qwenRefreshPath   = "/api/v1/deviceToken/refresh"
	qwenAccountPath   = "/api/v1/adapter/user/account-context?include=user,plan,quota"
	qwenClientVersion = "2.1.0"
	qwenRelease       = "2.1.0-26111315"
	qwenFlowTTL       = 10 * time.Minute
)

// qwenFlow holds the state of one in-flight device authorization.
type qwenFlow struct {
	verifier  string
	challenge string
	nonce     string
	machineID string
}

func qwenHeaders() http.Header {
	h := http.Header{}
	h.Set("Accept", "application/json")
	h.Set("User-Agent", "QwenWork/"+qwenClientVersion)
	h.Set("X-QwenWork-Version", qwenClientVersion)
	h.Set("X-QwenWork-Release-Version", qwenRelease)
	h.Set("X-QwenWork-Channel", "stable")
	return h
}

func qwenRandomURLSafe(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func qwenUUID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}

// qwenStart builds the authorization URL and the PKCE material for it.
func qwenStart() (qwenFlow, string, error) {
	var f qwenFlow
	verifier, err := qwenRandomURLSafe(48)
	if err != nil {
		return f, "", err
	}
	sum := sha256.Sum256([]byte(verifier))
	nonce, err := qwenUUID()
	if err != nil {
		return f, "", err
	}
	machineID, err := qwenUUID()
	if err != nil {
		return f, "", err
	}
	f = qwenFlow{
		verifier:  verifier,
		challenge: base64.RawURLEncoding.EncodeToString(sum[:]),
		nonce:     nonce,
		machineID: machineID,
	}
	q := url.Values{}
	q.Set("challenge", f.challenge)
	q.Set("challenge_method", "S256")
	q.Set("nonce", f.nonce)
	q.Set("machine_id", f.machineID)
	q.Set("client_id", qwenClientID)
	q.Set("redirect_uri", qwenRedirectURI)
	return f, qwenGateway + qwenDevicePage + "?" + q.Encode(), nil
}

// qwenPoll checks whether the user completed the authorization. It returns
// nil tokens while the flow is still pending.
func (c *Client) qwenPoll(ctx context.Context, f qwenFlow) (map[string]any, error) {
	q := url.Values{}
	q.Set("nonce", f.nonce)
	q.Set("verifier", f.verifier)
	q.Set("challenge_method", "S256")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, qwenGateway+qwenPollPath+"?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header = qwenHeaders()
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, nil // still pending
	}
	payload, err := readJSONMap(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	if _, ok := payload["token"]; !ok {
		return nil, nil
	}
	// Guard against a mismatched response being replayed into this flow.
	if got, ok := payload["nonce"].(string); ok && got != f.nonce {
		return nil, fmt.Errorf("授权响应与本次登录不匹配，请重新授权")
	}
	if got, ok := payload["code_challenge"].(string); ok && got != f.challenge {
		return nil, fmt.Errorf("授权响应与本次登录不匹配，请重新授权")
	}
	return payload, nil
}

// qwenRefresh exchanges a refresh token for a new access token.
func (c *Client) qwenRefresh(ctx context.Context, acc config.Account) (*TokenData, error) {
	refresh := strings.TrimSpace(acc.RefreshToken)
	if refresh == "" {
		return nil, fmt.Errorf("account %s has no refresh token", acc.ID)
	}
	body, _ := json.Marshal(map[string]any{"refresh_token": refresh, "target": "c"})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, qwenGateway+qwenRefreshPath, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header = qwenHeaders()
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	payload, err := readJSONMap(resp.Body)
	if err != nil {
		return nil, err
	}
	tok := qwenTokenFromPayload(payload)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || tok == nil || tok.BearerToken == "" {
		msg := firstStr(cleanStr(payload["message"]), cleanStr(payload["msg"]), fmt.Sprintf("HTTP %d", resp.StatusCode))
		return nil, fmt.Errorf("token refresh failed (%d): %s", resp.StatusCode, truncate(msg, 200))
	}
	if tok.RefreshToken == "" {
		tok.RefreshToken = refresh
	}
	return tok, nil
}

// qwenTokenFromPayload reads the token fields from a poll/refresh response.
func qwenTokenFromPayload(payload map[string]any) *TokenData {
	if payload == nil {
		return nil
	}
	access := firstStr(
		cleanStr(payload["device_token"]),
		cleanStr(payload["token"]),
		cleanStr(payload["access_token"]),
	)
	if access == "" {
		return nil
	}
	tok := &TokenData{
		BearerToken:  access,
		RefreshToken: cleanStr(payload["refresh_token"]),
	}
	if v, ok := asInt64(payload["expires_at"]); ok && v > 0 {
		// expires_at is an absolute unix second value.
		tok.ExpiresIn = v - time.Now().Unix()
		if tok.ExpiresIn < 0 {
			tok.ExpiresIn = 0
		}
	} else if v, ok := asInt64(payload["expires_in"]); ok && v > 0 {
		tok.ExpiresIn = v
	}
	if v, ok := asInt64(payload["refresh_token_expires_at"]); ok && v > 0 {
		tok.RefreshExpiresIn = v - time.Now().Unix()
	}
	return tok
}

// qwenAccountFromToken builds an Account from the device-flow tokens. The JWT
// carries user_id (uid) which the signature requires.
func qwenAccountFromToken(tok *TokenData, machineID, label string) config.Account {
	claims := DecodeJWT(tok.BearerToken)
	uid := firstStr(cleanStr(claims["user_id"]), cleanStr(claims["sub"]))
	email := cleanStr(claims["email"])
	name := firstStr(cleanStr(claims["name"]), uid)

	nowMs := time.Now().UnixMilli()
	var expMs int64
	if tok.ExpiresIn > 0 {
		expMs = nowMs + tok.ExpiresIn*1000
	} else if e, ok := asInt64(claims["exp"]); ok && e > 0 {
		expMs = e * 1000
	}
	return config.Account{
		Label:          firstStr(strings.TrimSpace(label), name, uid, "QwenWork"),
		Product:        config.ProductQwenWork,
		Site:           config.SiteDomestic,
		Enabled:        true,
		UserID:         uid,
		UserName:       name,
		Email:          email,
		Domain:         qwenGateway,
		BearerToken:    strings.TrimSpace(tok.BearerToken),
		RefreshToken:   strings.TrimSpace(tok.RefreshToken),
		TokenExpiresAt: expMs,
		CreatedAt:      nowMs,
		UpdatedAt:      nowMs,
		ModelCooldowns: map[string]int64{},
	}
}
