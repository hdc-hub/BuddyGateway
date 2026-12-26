package upstream

import (
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

func TestStreamCompletionMarkers(t *testing.T) {
	for _, qwen := range []bool{false, true} {
		for _, tc := range []struct {
			name, end string
			ok        bool
		}{
			{"truncated", "", false}, {"done", "data: [DONE]\n", true},
			{"finish", "data: {\"choices\":[{\"finish_reason\":\"stop\"}]}\n", true},
			{"wrapped", "data: {\"body\":\"[DONE]\"}\n", qwen},
		} {
			data := strings.NewReader("data: {\"choices\":[{\"delta\":{\"content\":\"part\"}}]}\n" + tc.end)
			finished := false
			onEvent := func(ev StreamEvent) {
				if ev.Type == "finish" {
					finished = true
				}
			}
			read := readChatSSE
			if qwen {
				read = (&Client{}).qwenReadStream
			}
			res, err := read(data, "m", time.Now(), onEvent)
			if !res.Started || finished != tc.ok || (err == nil) != tc.ok || (!tc.ok && !errors.Is(err, ErrIncompleteStream)) {
				t.Errorf("qwen=%t %s finish=%t err=%v", qwen, tc.name, finished, err)
			}
		}
	}
}

func TestIdleTimeout(t *testing.T) {
	r, w := io.Pipe()
	defer r.Close()
	defer w.Close()
	reader := idleReader{r, func() { w.Close() }, 10 * time.Millisecond}
	if _, err := reader.Read(make([]byte, 1)); !errors.Is(err, ErrStreamIdle) {
		t.Fatalf("idle read: %v", err)
	}
}
