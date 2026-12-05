package router

import (
	"errors"
	"testing"
)

func TestClassifyProbeError(t *testing.T) {
	cases := []struct {
		msg  string
		want string
	}{
		{"upstream HTTP 400 (code 11158): model [gpt-6-astra] is not allowed for user type [personal_free_user]", "unsupported"},
		{"upstream HTTP 400 (code 11102): model [glm-5.0] service info not found", "unsupported"},
		{"upstream HTTP 400 (code 11150): the reasoning effort value is not supported by the current model", "unsupported"},
		{"upstream HTTP 402 (code 14018): credits exhausted", "quota"},
		{"upstream HTTP 429 (code 14003): too many requests", "rate_limited"},
	}
	for _, c := range cases {
		if got := classifyProbeError(errors.New(c.msg)); got != c.want {
			t.Errorf("classifyProbeError(%q) = %q, want %q", c.msg, got, c.want)
		}
	}
}
