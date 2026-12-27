package server

import "testing"

func TestNormalizeChannelPath(t *testing.T) {
	cases := map[string]string{
		"/workbuddy":                           "/workbuddy/health",
		"/workbuddy/":                          "/workbuddy/health",
		"/workbuddy/v1/models":                 "/workbuddy/v1/models",
		"/workbuddy/models":                    "/workbuddy/v1/models",
		"/workbuddy/v1/v1/models":              "/workbuddy/v1/models",
		"/workbuddy/v1/messages":               "/workbuddy/v1/messages",
		"/workbuddy/messages":                  "/workbuddy/v1/messages",
		"/workbuddy/v1/v1/messages":            "/workbuddy/v1/messages",
		"/workbuddy/health":                    "/workbuddy/health",
		"/workbuddy-ai/v1/models":              "/workbuddy-ai/v1/models",
		"/workbuddy-ai/v1/v1/chat/completions": "/workbuddy-ai/v1/chat/completions",
		"/workbuddy-ai/v1/messages":            "/workbuddy-ai/v1/messages",
		"/qwenwork":                            "/qwenwork/health",
		"/qwenwork/models":                     "/qwenwork/v1/models",
		"/qwenwork/v1/v1/messages":             "/qwenwork/v1/messages",
		"/qwenwork/messages":                   "/qwenwork/v1/messages",
		"/qwenwork-intl":                       "/qwenwork-intl/health",
		"/qwenwork-intl/models":                "/qwenwork-intl/v1/models",
		"/qwenwork-intl/v1/v1/messages":        "/qwenwork-intl/v1/messages",
		"/qwenwork-intl/messages":              "/qwenwork-intl/v1/messages",
		"/health":                              "/health",
		"/v1/models":                           "/v1/models",
		"/admin/status":                        "/admin/status",
	}
	for in, want := range cases {
		if got := normalizeChannelPath(in); got != want {
			t.Errorf("normalizeChannelPath(%q) = %q, want %q", in, got, want)
		}
	}
}
