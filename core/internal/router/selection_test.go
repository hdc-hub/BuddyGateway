package router

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"buddy-gateway/internal/config"
)

func TestChannelCandidatesAndCatalog(t *testing.T) {
	store, err := config.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r := New(store, nil, nil)
	const product = config.ProductWorkBuddy
	for _, id := range []string{"unsupported", "missing", "limited", "ready", "ready2", "other"} {
		acc := config.Account{ID: id, Product: product, Enabled: true, BearerToken: "test", Models: []config.ModelInfo{{ID: "m"}}}
		switch id {
		case "missing":
			acc.Models[0].ID = "different"
		case "limited":
			acc.Credits.Remaining = new(float64)
		case "other":
			acc.Product = config.ProductCodeBuddy
		}
		if _, err := store.UpsertAccount(acc); err != nil {
			t.Fatal(err)
		}
	}
	setProbe := func(when time.Time) {
		t.Helper()
		if err := store.SetModelStatus("unsupported", "m", config.ModelStatus{CheckedAt: when.UnixMilli(), Reason: "unsupported"}); err != nil {
			t.Fatal(err)
		}
	}
	setProbe(time.Now())
	group := r.ChannelModelsFor(product)
	stats := r.ChannelCounts()[product]
	if stats.Chat != group.ChatTotal || stats.Excluded != group.UnavailableN+group.StaticExcluded || stats.Accounts != 5 {
		t.Fatalf("bad status counts %+v", stats)
	}
	if group.ChatTotal != 2 || group.UnavailableN != 0 {
		t.Fatalf("first account masked usable model: %+v", group)
	}
	for i := range 6 {
		sel, err := r.SelectChannelAccount(context.Background(), product, "m", false)
		if err != nil || sel.Account.ID != []string{"ready", "ready2"}[i%2] {
			t.Fatalf("round %d account %q: %v", i, sel.Account.ID, err)
		}
	}
	r.MarkCooldown("ready", "M", time.Minute)
	sel, err := r.SelectChannelAccount(context.Background(), product, "m", false)
	if err != nil || sel.Account.ID != "ready2" {
		t.Fatalf("cooldown selection %q %v", sel.Account.ID, err)
	}
	if _, err := r.AlternateAccount(context.Background(), sel.Account, "m"); err == nil {
		t.Fatal("unexpected alternate")
	}
	setProbe(time.Now().Add(-25 * time.Hour))
	alt, err := r.AlternateAccount(context.Background(), sel.Account, "m")
	if err != nil || alt.Account.ID != "unsupported" {
		t.Fatalf("expired probe %q %v", alt.Account.ID, err)
	}
}

func TestIdleSyncDoesNotRewriteAccount(t *testing.T) {
	store, err := config.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli()
	acc, err := store.UpsertAccount(config.Account{ID: "idle", Product: config.ProductWorkBuddy, Enabled: true, BearerToken: "test", LastError: "login failed", Models: []config.ModelInfo{{ID: "m"}}, ModelsUpdatedAt: now, Credits: config.CreditsSnapshot{UpdatedAt: now}})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(store.DataDir(), "accounts.json")
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	got, err := New(store, nil, nil).SyncAccount(context.Background(), acc.ID, false)
	if err != nil || got.LastError != acc.LastError {
		t.Fatalf("idle sync lost error: %v", err)
	}
	after, err := os.Stat(path)
	if err != nil || !os.SameFile(before, after) {
		t.Fatalf("idle sync rewrote file: %v", err)
	}
}
