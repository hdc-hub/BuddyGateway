package router

import (
	"buddy-gateway/internal/config"
	"context"
	"testing"
)

func TestRetainSnapshotOnFailure(t *testing.T) {
	a := config.Account{Models: []config.ModelInfo{{}}, ModelsSource: "live", ModelsUpdatedAt: 1}
	applyCatalog(&a, []config.ModelInfo{{}, {}}, "qwenwork_intl_tiers", nil)
	if len(a.Models) != 1 || a.ModelsSource != "live" || a.ModelsUpdatedAt != 1 || a.CatalogWarning == "" {
		t.Fatal("lost valid catalog")
	}
	applyCatalog(&a, []config.ModelInfo{{}, {}}, "new", nil)
	if len(a.Models) != 2 || a.CatalogWarning != "" {
		t.Fatal("catalog recovery")
	}
	x := 2.5
	c := mergeCredits(config.CreditsSnapshot{Remaining: &x, UpdatedAt: 10}, config.CreditsSnapshot{LastError: "offline", UpdatedAt: 20})
	if c.Remaining == nil || *c.Remaining != x || c.UpdatedAt != 10 || c.LastError == "" {
		t.Fatal("lost balance")
	}
}
func TestSyncJoinAndCancel(t *testing.T) {
	f := &syncFlight{done: make(chan struct{}), force: true, account: config.Account{ID: "x"}}
	r := Router{flights: map[string]*syncFlight{"x": f}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := r.SyncAccount(ctx, "x", true); err != context.Canceled {
		t.Fatal(err)
	}
	close(f.done)
	for _, force := range []bool{true, false} {
		if a, err := r.SyncAccount(context.Background(), "x", force); err != nil || a.ID != "x" {
			t.Fatal(err)
		}
	}
}
