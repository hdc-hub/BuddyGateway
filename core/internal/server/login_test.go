package server

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"buddy-gateway/internal/auth"
	"buddy-gateway/internal/config"
	"buddy-gateway/internal/router"
	"buddy-gateway/internal/upstream"
)

type loginFixture struct{ email string }

func (f *loginFixture) RoundTrip(req *http.Request) (*http.Response, error) {
	var body string
	switch req.URL.Path {
	case "/v2/plugin/auth/state":
		body = `{"code":0,"data":{"state":"fixture","authUrl":"https://example.invalid/login"}}`
	case "/v2/plugin/auth/token":
		claims := fmt.Sprintf(`{"email":%q,"name":"same display name"}`, f.email)
		payload := base64.RawURLEncoding.EncodeToString([]byte(claims))
		body = fmt.Sprintf(`{"code":0,"data":{"accessToken":"test.%s.fixture","expiresIn":7200}}`, payload)
	case "/billing/meter/get-user-resource":
		body = `{"code":0,"Accounts":[]}`
	default:
		body = `{"data":{"models":[{"id":"fixture","name":"Example"}]}}`
	}
	return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func TestOAuthPollReportsCreatedAndUpdated(t *testing.T) {
	store, err := config.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := &loginFixture{}
	client := &http.Client{Transport: f}
	r := router.New(store, auth.NewClient(client), &upstream.Client{HTTP: client})
	admin := NewAdminServer(NewProxyServer(r, NewLogRing(5)), "")
	var previous string
	for i, email := range []string{"first@example.invalid", "first@example.invalid", "second@example.invalid"} {
		f.email = email
		start := httptest.NewRecorder()
		admin.handleOAuthStart(start, httptest.NewRequest("POST", "/admin/oauth/start", strings.NewReader(`{"product":"codebuddy","site":"global"}`)))
		var session struct {
			ID string `json:"sessionId"`
		}
		if err := json.Unmarshal(start.Body.Bytes(), &session); err != nil || session.ID == "" {
			t.Fatal("login did not start")
		}
		w := httptest.NewRecorder()
		admin.handleOAuthPoll(w, httptest.NewRequest("GET", "/admin/oauth/poll?sessionId="+session.ID, nil))
		var outcome struct {
			Status  string               `json:"status"`
			Created *bool                `json:"created"`
			Account config.PublicAccount `json:"account"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &outcome); err != nil {
			t.Fatal(err)
		}
		if outcome.Status != "success" || outcome.Created == nil || *outcome.Created != (i != 1) || outcome.Account.Email != email || outcome.Account.ID == "" {
			t.Fatalf("incorrect login result on attempt %d", i+1)
		}
		if (outcome.Account.ID == previous) != (i == 1) {
			t.Fatal("incorrect account match")
		}
		if strings.Contains(w.Body.String(), "test.") {
			t.Fatal("unexpected private credential in response")
		}
		previous = outcome.Account.ID
	}
	if len(store.Accounts()) != 2 {
		t.Fatal("expected two distinct identities")
	}
}
