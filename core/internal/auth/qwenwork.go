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
//
// There are two sites, each with its own Ory issuer, gateway and device
// wrapper:
//   - domestic (qwenwork.cn): wrapper client id e883ade2-…, redirect
//     qwenwork-cn://, issuer client id equals the wrapper client id.
//   - international (qwenwork.ai): the wrapper only accepts the brand's
//     oauthClientId cc65e5fc-… with redirect qwenwork:// and then forwards to
//     the issuer client qwenwork-desktop-app with its own registered callback.
//     The refresh body must carry the wrapper pair that minted the token.
// ---------------------------------------------------------------------------

const (
	qwenDevicePage    = "/device/selectAccounts"
	qwenPollPath      = "/api/v1/deviceToken/poll"
	qwenRefreshPath   = "/api/v1/deviceToken/refresh"
	qwenAccountPath   = "/api/v1/adapter/user/account-context?include=user,plan,quota"
	qwenClientVersion = "2.1.0"
	qwenRelease       = "2.1.0-26111315"
	qwenFlowTTL       = 10 * time.Minute
)

// qwenSite holds the per-site OAuth/wrapper parameters.
type qwenSite struct {
	gateway         string
	wrapperClient   string // client_id sent to the device wrapper
	wrapperRedirect string // redirect_uri sent to the device wrapper
}

var (
	qwenSiteDomestic = qwenSite{
		gateway:         "https://gateway.qwenwork.cn",
		wrapperClient:   "e883ade2-e6e3-4d6d-adf7-f92ceff5fdcb",
		wrapperRedirect: "qwenwork-cn://",
	}
	qwenSiteIntl = qwenSite{
		gateway:         "https://gateway.qwenwork.ai",
		wrapperClient:   "cc65e5fc-05bd-4f5d-a4e8-0df19aa3d75a",
		wrapperRedirect: "qwenwork://",
	}
)

// qwenSiteFor returns the site parameters for an account/product. The site is
// implied by the product: qwenwork is domestic, qwenwork-intl is global.
func qwenSiteFor(product string) qwenSite {
	if config.NormalizeProduct(product) == config.ProductQwenWorkIntl {
		return qwenSiteIntl
	}
	return qwenSiteDomestic
}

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
func qwenStart(site qwenSite) (qwenFlow, string, error) {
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
	q.Set("client_id", site.wrapperClient)
	q.Set("redirect_uri", site.wrapperRedirect)
	return f, site.gateway + qwenDevicePage + "?" + q.Encode(), nil
}

// qwenPoll checks whether the user completed the authorization. It returns
// nil tokens while the flow is still pending.
func (c *Client) qwenPoll(ctx context.Context, f qwenFlow, site qwenSite) (map[string]any, error) {
	q := url.Values{}
	q.Set("nonce", f.nonce)
	q.Set("verifier", f.verifier)
	q.Set("challenge_method", "S256")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, site.gateway+qwenPollPath+"?"+q.Encode(), nil)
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
	site := qwenSiteFor(acc.Product)
	body := map[string]any{"refresh_token": refresh, "target": "c"}
	if config.NormalizeProduct(acc.Product) == config.ProductQwenWorkIntl {
		// The international gateway refuses a refresh unless it carries the
		// wrapper client pair that minted the device token.
		body["client_id"] = site.wrapperClient
		body["redirect_uri"] = site.wrapperRedirect
	}
	raw, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, site.gateway+qwenRefreshPath, bytes.NewReader(raw))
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
func qwenAccountFromToken(tok *TokenData, machineID, label string, site qwenSite, product string) config.Account {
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
	if product == "" {
		product = config.ProductQwenWork
	}
	accountSite := config.SiteDomestic
	if config.NormalizeProduct(product) == config.ProductQwenWorkIntl {
		accountSite = config.SiteGlobal
	}
	return config.Account{
		Label:          firstStr(strings.TrimSpace(label), name, uid, "QwenWork"),
		Product:        config.NormalizeProduct(product),
		Site:           accountSite,
		Enabled:        true,
		UserID:         uid,
		UserName:       name,
		Email:          email,
		Domain:         site.gateway,
		BearerToken:    strings.TrimSpace(tok.BearerToken),
		RefreshToken:   strings.TrimSpace(tok.RefreshToken),
		TokenExpiresAt: expMs,
		CreatedAt:      nowMs,
		UpdatedAt:      nowMs,
		ModelCooldowns: map[string]int64{},
	}
}
