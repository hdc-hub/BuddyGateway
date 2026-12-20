package upstream

import (
	"net/http"
	"testing"
)

func TestApplyReasoningPreservesMedium(t *testing.T) {
	body := map[string]any{}
	applyReasoning(body, "", nil, "medium")
	if got := body["reasoning_effort"]; got != "medium" {
		t.Fatalf("default medium: got %v, want medium", got)
	}

	body = map[string]any{}
	applyReasoning(body, "medium", nil, "")
	if got := body["reasoning_effort"]; got != "medium" {
		t.Fatalf("explicit medium: got %v, want medium", got)
	}

	body = map[string]any{}
	applyReasoning(body, "minimal", nil, "")
	if got := body["reasoning_effort"]; got != "low" {
		t.Fatalf("minimal: got %v, want low", got)
	}

	body = map[string]any{}
	applyReasoning(body, "xhigh", nil, "")
	if got := body["reasoning_effort"]; got != "high" {
		t.Fatalf("xhigh: got %v, want high", got)
	}

	body = map[string]any{}
	applyReasoning(body, "none", nil, "")
	if _, ok := body["reasoning_effort"]; ok {
		t.Fatalf("none should not force reasoning_effort")
	}
}

func TestParseResponseErrorExtractsWWWAuthenticateAndHidesHTML(t *testing.T) {
	resp := &http.Response{
		StatusCode: http.StatusUnauthorized,
		Header: http.Header{
			"Www-Authenticate": []string{`Bearer realm="copilot", error="invalid_token", error_description="Session has been revoked, please login again"`},
		},
	}
	_, msg := parseResponseError(resp, []byte(`<html><head><title>401 Authorization Required</title></head></html>`))
	if msg != "invalid_token: Session has been revoked, please login again" {
		t.Fatalf("unexpected message: %q", msg)
	}

	respNoHdr := &http.Response{StatusCode: http.StatusUnauthorized, Header: http.Header{}}
	_, msg2 := parseResponseError(respNoHdr, []byte(`<html><body>401</body></html>`))
	if msg2 != "Unauthorized" {
		t.Fatalf("expected status text fallback, got %q", msg2)
	}
}
