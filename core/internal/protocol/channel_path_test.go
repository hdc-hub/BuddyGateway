package protocol

import (
	"testing"

	"buddy-gateway/internal/config"
)

func TestChannelFromPathIncludesQwenWorkIntl(t *testing.T) {
	cases := map[string]string{
		"/workbuddy/v1/models":               config.ProductWorkBuddy,
		"/workbuddy-ai/v1/messages":          config.ProductCodeBuddy,
		"/qwenwork/v1/chat/completions":      config.ProductQwenWork,
		"/qwenwork-intl/v1/models":           config.ProductQwenWorkIntl,
		"/qwenwork-intl/v1/chat/completions": config.ProductQwenWorkIntl,
		"/qwenwork-intl/health":              config.ProductQwenWorkIntl,
		"/v1/models":                         "",
	}
	for path, want := range cases {
		if got := ChannelFromPath(path); got != want {
			t.Errorf("ChannelFromPath(%q) = %q, want %q", path, got, want)
		}
	}
}
