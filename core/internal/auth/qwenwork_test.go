package auth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"buddy-gateway/internal/config"
)

func TestQwenSiteParamsDiffer(t *testing.T) {
	dom := qwenSiteFor(config.ProductQwenWork)
	intl := qwenSiteFor(config.ProductQwenWorkIntl)
	if dom.gateway == intl.gateway {
		t.Fatalf("domestic and international gateways must differ: %q", dom.gateway)
	}
	if dom.wrapperClient == intl.wrapperClient {
		t.Fatal("wrapper client ids must differ between sites")
	}
	if dom.wrapperRedirect == intl.wrapperRedirect {
		t.Fatal("wrapper redirects must differ between sites")
	}
	if !strings.Contains(intl.gateway, "qwenwork.ai") {
		t.Fatalf("intl gateway = %q", intl.gateway)
	}
	if !strings.Contains(dom.gateway, "qwenwork.cn") {
		t.Fatalf("domestic gateway = %q", dom.gateway)
	}
}

func TestQwenStartBuildsPerSiteURL(t *testing.T) {
	for _, tc := range []struct {
		product  string
		wantHost string
		wantID   string
		wantRed  string
	}{
		{config.ProductQwenWork, "gateway.qwenwork.cn", "e883ade2-e6e3-4d6d-adf7-f92ceff5fdcb", "qwenwork-cn://"},
		{config.ProductQwenWorkIntl, "gateway.qwenwork.ai", "cc65e5fc-05bd-4f5d-a4e8-0df19aa3d75a", "qwenwork://"},
	} {
		flow, authURL, err := qwenStart(qwenSiteFor(tc.product))
		if err != nil {
			t.Fatalf("%s: %v", tc.product, err)
		}
		u, err := url.Parse(authURL)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(u.Host, tc.wantHost) {
			t.Errorf("%s: host = %q, want %q", tc.product, u.Host, tc.wantHost)
		}
		q := u.Query()
		if q.Get("client_id") != tc.wantID {
			t.Errorf("%s: client_id = %q, want %q", tc.product, q.Get("client_id"), tc.wantID)
		}
		if q.Get("redirect_uri") != tc.wantRed {
			t.Errorf("%s: redirect_uri = %q, want %q", tc.product, q.Get("redirect_uri"), tc.wantRed)
		}
		if q.Get("challenge_method") != "S256" || q.Get("challenge") == "" || q.Get("nonce") == "" || q.Get("machine_id") == "" {
			t.Errorf("%s: incomplete PKCE query: %v", tc.product, q)
		}
		if flow.verifier == "" || flow.challenge == "" {
			t.Errorf("%s: missing flow material", tc.product)
		}
	}
}

func TestQwenRefreshBodyForIntlCarriesWrapperPair(t *testing.T) {
	var gotBody map[string]any
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &gotBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"device_token":"new-token","refresh_token":"new-refresh","expires_in":3600}`))
	}))
	defer srv.Close()

	c := &Client{HTTP: srv.Client()}
	// qwenRefresh resolves the gateway from the site constant, so point the
	// package-level intl site at the test server for the duration of the test.
	orig := qwenSiteIntl
	qwenSiteIntl = qwenSite{gateway: srv.URL, wrapperClient: "cc65e5fc-05bd-4f5d-a4e8-0df19aa3d75a", wrapperRedirect: "qwenwork://"}
	defer func() { qwenSiteIntl = orig }()

	tok, err := c.qwenRefresh(context.Background(), config.Account{
		Product: config.ProductQwenWorkIntl, Site: config.SiteGlobal, RefreshToken: "old-refresh",
	})
	if err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if tok.BearerToken != "new-token" {
		t.Fatalf("token = %q", tok.BearerToken)
	}
	if gotPath != "/api/v1/deviceToken/refresh" {
		t.Fatalf("path = %q", gotPath)
	}
	if gotBody["client_id"] != "cc65e5fc-05bd-4f5d-a4e8-0df19aa3d75a" {
		t.Fatalf("intl refresh must carry wrapper client_id: %v", gotBody)
	}
	if gotBody["redirect_uri"] != "qwenwork://" {
		t.Fatalf("intl refresh must carry wrapper redirect_uri: %v", gotBody)
	}
	if gotBody["refresh_token"] != "old-refresh" || gotBody["target"] != "c" {
		t.Fatalf("unexpected refresh body: %v", gotBody)
	}
}

func TestQwenRefreshBodyForDomesticUnchanged(t *testing.T) {
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &gotBody)
		_, _ = w.Write([]byte(`{"device_token":"t2","expires_in":3600}`))
	}))
	defer srv.Close()
	orig := qwenSiteDomestic
	qwenSiteDomestic = qwenSite{gateway: srv.URL, wrapperClient: "e883ade2-e6e3-4d6d-adf7-f92ceff5fdcb", wrapperRedirect: "qwenwork-cn://"}
	defer func() { qwenSiteDomestic = orig }()

	c := &Client{HTTP: srv.Client()}
	if _, err := c.qwenRefresh(context.Background(), config.Account{
		Product: config.ProductQwenWork, Site: config.SiteDomestic, RefreshToken: "r",
	}); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if _, has := gotBody["client_id"]; has {
		t.Fatalf("domestic refresh body must not gain the wrapper pair: %v", gotBody)
	}
	if _, has := gotBody["redirect_uri"]; has {
		t.Fatalf("domestic refresh body must not gain redirect_uri: %v", gotBody)
	}
}

func TestQwenAccountFromTokenUsesSiteAndProduct(t *testing.T) {
	// Minimal unsigned JWT-like token; DecodeJWT just splits and decodes the payload.
	payload := `{"user_id":"u1","email":"a@b.c","name":"N"}`
	tok := &TokenData{BearerToken: "h." + base64URL(payload) + ".s", RefreshToken: "r", ExpiresIn: 60}
	acc := qwenAccountFromToken(tok, "mid", "lbl", qwenSiteFor(config.ProductQwenWorkIntl), config.ProductQwenWorkIntl)
	if acc.Product != config.ProductQwenWorkIntl || acc.Site != config.SiteGlobal {
		t.Fatalf("intl account product/site = %q/%q", acc.Product, acc.Site)
	}
	if acc.Domain != "https://gateway.qwenwork.ai" {
		t.Fatalf("intl account domain = %q", acc.Domain)
	}
	dom := qwenAccountFromToken(tok, "mid", "lbl", qwenSiteFor(config.ProductQwenWork), config.ProductQwenWork)
	if dom.Product != config.ProductQwenWork || dom.Site != config.SiteDomestic || dom.Domain != "https://gateway.qwenwork.cn" {
		t.Fatalf("domestic account = %+v", dom)
	}
}

func base64URL(s string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(s))
}
