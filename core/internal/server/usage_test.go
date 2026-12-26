package server

import (
	"buddy-gateway/internal/protocol"
	"fmt"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestUsageRollupAndRetention(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.db")
	now := time.Now()
	l := NewLogRing(5)
	if err := l.OpenUsage(path); err != nil {
		t.Fatal(err)
	}
	for i, n := range []int{91, 30, 7, 6, 1, 0, 0} {
		status := 200
		if i == 6 {
			status = 502
		}
		l.Record(protocol.LogEntry{Timestamp: now.AddDate(0, 0, -n).UnixMilli(), Path: "/workbuddy/v1/messages", Model: "a'b", AccountID: "a", AccountLabel: "test", PromptTokens: 10, OutputTokens: 2, CachedTokens: 4, FirstTokenMs: 10, LatencyMs: 200, Status: status})
	}
	if err := l.CloseUsage(); err != nil {
		t.Fatal(err)
	}
	l = NewLogRing(4)
	if err := l.OpenUsage(path); err != nil {
		t.Fatal(err)
	}
	defer l.CloseUsage()
	if l.TotalRequests.Load() != 7 || l.SuccessRequests.Load() != 6 || l.TotalPromptTok.Load() != 70 || l.TotalOutputTok.Load() != 14 {
		t.Fatal("wrong persisted totals")
	}
	for period, want := range map[string]int64{"today": 2, "yesterday": 1, "7d": 4, "30d": 5, "all": 7} {
		data, err := l.usage.report(period, now, 0, false, false)
		if err != nil {
			t.Fatal(err)
		}
		var count int64
		for _, r := range data.([]usageRow) {
			if r.Model != "a'b" || r.Product != "workbuddy" || r.Account != "a" || r.Cached != r.Requests*4 || r.Output != 2*r.Requests || r.Input != r.Requests*10 || r.Latency != 200*r.Requests {
				t.Fatalf("bad row %+v", r)
			}
			count += r.Requests
		}
		if count != want {
			t.Errorf("%s got %d want %d", period, count, want)
		}
	}
	data, err := l.usage.report("all", now, 0, true, false)
	if err != nil || len(data.([]callDetail)) != 6 {
		t.Fatalf("retention: %v %v", data, err)
	}
}

func TestUsagePaginationAndChannelSplit(t *testing.T) {
	l := NewLogRing(2)
	if err := l.OpenUsage(filepath.Join(t.TempDir(), "usage.db")); err != nil {
		t.Fatal(err)
	}
	defer l.CloseUsage()
	now := time.Now()
	for i := 0; i < 120; i++ {
		path := "/workbuddy-ai/v1/chat/completions"
		if i%2 == 1 {
			path = "/qwenwork/v1/messages"
		}
		l.Record(protocol.LogEntry{Timestamp: now.UnixMilli(), Path: path, Model: "same", Status: 200, PromptTokens: 11, OutputTokens: 7, CachedTokens: 3})
	}
	rows, err := l.usage.report("today", now, 0, false, false)
	if err != nil {
		t.Fatal(err)
	}
	groups := rows.([]usageRow)
	if len(groups) != 2 || groups[0].Product == groups[1].Product || groups[0].Requests != 60 || groups[1].Requests != 60 {
		t.Fatalf("wrong channel split: %+v", groups)
	}
	var before int64
	seen := map[int64]bool{}
	for n, want := range []int{51, 51, 20} {
		data, err := l.usage.report("all", now, before, true, false)
		if err != nil {
			t.Fatal(err)
		}
		page := data.([]callDetail)
		if len(page) != want {
			t.Fatalf("page %d length %d", n, len(page))
		}
		for _, item := range page[:min(50, len(page))] {
			if seen[item.ID] || item.Input+item.Output != 18 {
				t.Fatalf("invalid record %+v", item)
			}
			seen[item.ID] = true
			before = item.ID
		}
	}
	if len(seen) != 120 {
		t.Fatalf("found %d records", len(seen))
	}
}

func TestUsageDiagnosticsFilterAndLegacyMigration(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "usage.db")
	now := time.Now()
	day := now.Format(time.DateOnly)

	// Create an old 14-column database before diagnostics columns existed.
	legacyTS := now.Add(-time.Minute).UnixMilli()
	cmd := exec.Command("sqlite3", dbPath, fmt.Sprintf(`
CREATE TABLE calls(
 id INTEGER PRIMARY KEY AUTOINCREMENT, ts INTEGER, day TEXT, hour INTEGER,
 product TEXT, model TEXT, account TEXT, label TEXT, status INTEGER,
 input INTEGER, output INTEGER, cached INTEGER, first INTEGER, latency INTEGER
);
INSERT INTO calls VALUES(NULL, %d, '%s', %d, 'workbuddy', 'glm-5.4', 'acc1', '主号', 200, 10, 5, 0, 40, 120);
`, legacyTS, day, now.Hour()))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("seed legacy db: %v (%s)", err, out)
	}

	l := NewLogRing(10)
	if err := l.OpenUsage(dbPath); err != nil {
		t.Fatalf("OpenUsage migration: %v", err)
	}
	defer l.CloseUsage()

	l.Record(protocol.LogEntry{
		Timestamp: now.UnixMilli(),
		Protocol:  "anthropic",
		Method:    "POST",
		Path:      "/workbuddy/v1/messages",
		Model:     "glm-5.4",
		AccountID: "acc1",
		Status:    502,
		Stream:    true,
		LatencyMs: 310,
		Error:     "upstream HTTP 502: bad gateway",
	})
	l.Record(protocol.LogEntry{
		Timestamp:    now.UnixMilli(),
		Protocol:     "openai-chat",
		Method:       "POST",
		Path:         "/qwenwork/v1/chat/completions",
		Model:        "qwen4-max",
		AccountID:    "acc2",
		Status:       200,
		Stream:       false,
		FirstTokenMs: 85,
		LatencyMs:    220,
		PromptTokens: 20,
		OutputTokens: 10,
	})

	allData, err := l.usage.report("today", now, 0, true, false)
	if err != nil {
		t.Fatal(err)
	}
	all := allData.([]callDetail)
	if len(all) != 3 {
		t.Fatalf("expected 3 details, got %d", len(all))
	}
	failedData, err := l.usage.report("today", now, 0, true, true)
	if err != nil {
		t.Fatal(err)
	}
	failed := failedData.([]callDetail)
	if len(failed) != 1 {
		t.Fatalf("expected 1 failed detail, got %d", len(failed))
	}
	f := failed[0]
	if f.Protocol != "anthropic" || f.Method != "POST" || f.Path != "/workbuddy/v1/messages" || !f.Stream || f.Error != "upstream HTTP 502: bad gateway" {
		t.Fatalf("unexpected failed detail: %+v", f)
	}
}
