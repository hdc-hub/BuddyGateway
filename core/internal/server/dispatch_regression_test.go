package server

import (
	"buddy-gateway/internal/config"
	"buddy-gateway/internal/protocol"
	"buddy-gateway/internal/upstream"
	"path/filepath"
	"testing"
	"time"
)

func TestPersistDispatchAndOpening(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.db")
	l := NewLogRing(5)
	if err := l.OpenUsage(path); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	e := protocol.LogEntry{Timestamp: now.UnixMilli(), Product: "qwenwork", AccountID: "b", Status: 200, Model: "qwenwork-standard"}
	l.Record(e)
	e.DispatchTrace = upstream.DispatchTrace{Initial: "a", Attempts: 2, SwitchReason: "limited", Rounds: 1}
	l.Record(e)
	for i, x := range []float64{12, 18} {
		l.CaptureBalances([]config.Account{{ID: "b", Credits: config.CreditsSnapshot{Remaining: &x, UpdatedAt: now.UnixMilli() + int64(i)}}})
	}
	if err := l.CloseUsage(); err != nil {
		t.Fatal(err)
	}
	l = NewLogRing(5)
	if err := l.OpenUsage(path); err != nil {
		t.Fatal(err)
	}
	defer l.CloseUsage()
	rows, err := l.usage.query("all", now, 0, false, "")
	if err != nil {
		t.Fatal(err)
	}
	a := rows.([]usageRow)[0]
	if a.Model != "flash" || a.Requests != 2 || a.Attempts != 2 || a.Tracked != 1 || a.Switches != 1 {
		t.Fatalf("incorrect totals %+v", a)
	}
	data, err := l.usage.query("all", now, 0, true, "switched")
	if err != nil {
		t.Fatal(err)
	}
	d := data.([]callDetail)
	if len(d) != 1 || d[0].Initial != "a" || d[0].Account != "b" || d[0].Attempts != 2 {
		t.Fatal(d)
	}
	var ok bool
	if err := l.usage.run("SELECT openings.remaining,balances.remaining FROM openings JOIN balances USING(day,account)", func(s statement) { ok = s.num(0) == 12 && s.num(1) == 18 }); err != nil || !ok {
		t.Fatalf("wrong balance %v", err)
	}
}
