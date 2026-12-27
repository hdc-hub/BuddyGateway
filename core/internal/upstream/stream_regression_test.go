package upstream

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestQwenExplicitStreamRejections(t *testing.T) {
	for raw, status := range map[string]int{`{"code":6004}`: 429, `{"error":{"code":14018}}`: 402, `{"error":{"code":"rate_limit_exceeded"}}`: 429, `{"error":"bad"}`: 502} {
		for _, started := range []bool{false, true} {
			body := "data: " + raw + "\n\ndata: [DONE]\n"
			if started {
				body = `data: {"choices":[{"index":0,"delta":{"content":"hi"}}]}` + "\n\n" + body
			}
			result, err := (&Client{}).qwenReadStream(strings.NewReader(body), "test", time.Now(), nil)
			var ue *UpstreamError
			if !errors.As(err, &ue) || ue.Status != status || result.Started != started {
				t.Fatalf("status %d started %v: %v, %v", status, started, err, result.Started)
			}
		}
	}
}
