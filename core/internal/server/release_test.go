package server

import (
	"buddy-gateway/internal/config"
	"buddy-gateway/internal/protocol"
	"buddy-gateway/internal/router"
	"context"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPortConflictKeepsService(t *testing.T) {
	s, err := config.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	reserve := func() net.Listener {
		l, e := net.Listen("tcp", "127.0.0.1:0")
		if e != nil {
			t.Fatal(e)
		}
		return l
	}
	p := NewProxyServer(router.New(s, nil, nil), NewLogRing(10))
	old := reserve()
	busy := reserve()
	defer busy.Close()
	port := old.Addr().(*net.TCPAddr).Port
	_, err = s.UpdateConfig(func(c *config.Config) { c.Port = port })
	if err != nil {
		t.Fatal(err)
	}
	old.Close()
	if err = p.Start(); err != nil {
		t.Fatal(err)
	}
	defer p.Stop(context.Background())
	next := busy.Addr().(*net.TCPAddr).Port
	change := func(c *config.Config) { c.Port = next }
	if _, err = p.configure(&next, change); err == nil || s.Config().Port != port {
		t.Fatal("port not protected")
	}
	check := func(addr string) {
		res, err := http.Get("http://" + addr + "/health")
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != 200 {
			t.Fatal(res.StatusCode)
		}
	}
	check(old.Addr().String())
	busy.Close()
	if _, err = p.configure(&next, change); err != nil || s.Config().Port != next {
		t.Fatalf("handover: %v", err)
	}
	check(busy.Addr().String())
}
func TestUsageFiltersWarningsAndBalance(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.db")
	l := NewLogRing(5)
	if err := l.OpenUsage(path); err != nil {
		t.Fatal(err)
	}
	defer l.CloseUsage()
	now := time.Now()
	for _, status := range []int{200, 429, 499, 502} {
		l.Record(protocol.LogEntry{Timestamp: now.UnixMilli(), AccountID: "a", Status: status, UsageKnown: status == 200, Error: "example private text (code 123)"})
	}
	for _, filter := range []string{"limited", "canceled", "failed", "success"} {
		v, err := l.usage.query("today", now, 0, true, filter)
		if err != nil || len(v.([]callDetail)) != 1 {
			t.Fatalf("%s %v", filter, err)
		}
		row := v.([]callDetail)[0]
		if strings.Contains(row.Error, "private") || row.Known != (row.Status == 200) {
			t.Fatal(row)
		}
	}
	v, err := l.usage.query("all", now, 0, false, "")
	if err != nil {
		t.Fatal(err)
	}
	row := v.([]usageRow)[0]
	if row.Canceled != 1 || row.Limited != 1 || row.Missing != 3 || row.Requests != 4 {
		t.Fatal(row)
	}
	for i, n := range []float64{15.5, 14.1} {
		l.CaptureBalances([]config.Account{{ID: "a", Credits: config.CreditsSnapshot{Remaining: &n, UpdatedAt: now.UnixMilli() + int64(i)}}})
	}
	u := l.usage
	u.mu.Lock()
	defer u.mu.Unlock()
	if err := u.run("SELECT count(*),round(remaining*10) FROM balances", func(s statement) {
		if s.num(0) != 1 || s.num(1) != 141 {
			t.Fatal("bad snapshots")
		}
	}); err != nil {
		t.Fatal(err)
	}
}
