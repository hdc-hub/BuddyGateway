package upstream

import (
	"context"
	"errors"
	"io"
	"time"
)

var (
	ErrIncompleteStream = errors.New("upstream stream ended without a completion marker")
	ErrStreamIdle       = errors.New("upstream stream idle timeout")
)

// Limit each blocking read, not the total time spent generating a response.
// Cancel only this HTTP request, never other streams sharing its connection.
type idleReader struct {
	io.Reader
	cancel  context.CancelFunc
	timeout time.Duration
}

func (r idleReader) Read(p []byte) (int, error) {
	timer := time.AfterFunc(r.timeout, r.cancel)
	n, err := r.Reader.Read(p)
	if !timer.Stop() {
		return 0, ErrStreamIdle
	}
	return n, err
}
