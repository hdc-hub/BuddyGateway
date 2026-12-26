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
	policy := store.Schedule(product)
	policy.Mode = config.Balanced
	if _, err := store.SaveSchedule(product, policy); err != nil {
		t.Fatal(err)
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

func TestDispatchStrategies(t *testing.T) {
	dir := t.TempDir()
	s, err := config.NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	const product = config.ProductCodeBuddy
	for _, id := range []string{"a", "b", "c"} {
		acc := config.Account{ID: id, Product: product, Enabled: true, BearerToken: "fixture", Models: []config.ModelInfo{{ID: "m"}, {ID: "f", Free: true}}}
		if _, err := s.UpsertAccount(acc); err != nil {
			t.Fatal(err)
		}
	}
	r := New(s, nil, nil)
	pick := func(model, want string) {
		t.Helper()
		got, err := r.SelectChannelAccount(context.Background(), product, model, false)
		if err != nil || got.Account.ID != want {
			t.Fatalf("got %q expected %q (%v)", got.Account.ID, want, err)
		}
	}
	save := func(p config.Schedule) {
		t.Helper()
		if _, err := s.SaveSchedule(product, p); err != nil {
			t.Fatal(err)
		}
	}
	pick("m", "a")
	pick("m", "a")
	p := s.Schedule(product)
	p.Order = []string{"c", "b", "a"}
	save(p)
	pick("m", "c")
	r.MarkCooldown("c", "m", time.Minute)
	pick("m", "b")
	pick("f", "c")
	_, _, _ = s.UpdateAccount("c", func(a *config.Account) { a.ModelCooldowns = map[string]int64{}; a.Credits.Remaining = new(float64) })
	pick("m", "b")
	_, _, _ = s.UpdateAccount("c", func(a *config.Account) { a.Credits.Remaining = nil })
	s, err = config.NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	r = New(s, nil, nil)
	pick("m", "b")
	p.Mode = config.Manual
	p.Primary = "a"
	save(p)
	pick("m", "a")
	_, _, _ = s.UpdateAccount("a", func(a *config.Account) { a.Enabled = false })
	pick("m", "c")
	_, _, _ = s.UpdateAccount("a", func(a *config.Account) { a.Enabled = true })
	pick("m", "a")
	p.Mode = config.Balanced
	save(p)
	pick("m", "c")
	pick("m", "b")
	pick("m", "a")
	pick("m", "c")
	pick("f", "c")
	p.Order = []string{"b", "a", "other"}
	if _, err := s.SaveSchedule(product, p); err == nil {
		t.Fatal("accepted foreign id")
	}
}

func TestPlanProbeCoverageAndCancellation(t *testing.T) {
	store, err := config.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a", "b", "disabled"} {
		_, err = store.UpsertAccount(config.Account{ID: id, Enabled: id != "disabled", BearerToken: "test", Product: "workbuddy", Models: []config.ModelInfo{{ID: "m"}, {ID: "f", Free: true}, {ID: "auto"}}})
		if err != nil {
			t.Fatal(err)
		}
	}
	r := New(store, nil, nil)
	p := store.Schedule("workbuddy")
	p.Mode = config.Manual
	p.Primary = "b"
	if _, err = store.SaveSchedule("workbuddy", p); err != nil {
		t.Fatal(err)
	}
	quick := r.PlanProbe("workbuddy", "", false)
	if len(quick) != 2 || len(quick[0].Accounts) != 2 || quick[0].Accounts[0] != "b" || len(r.PlanProbe("workbuddy", "", true)) != 4 {
		t.Fatal(quick)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := r.RunProbe(ctx, quick, func(ProbeProgress) {}); err != context.Canceled {
		t.Fatal("cancellation")
	}
	r.MarkCooldown("b", "m", time.Minute)
	if r.AccountCatalogs("workbuddy")["b"].ChatTotal != 1 || len(r.PlanProbe("workbuddy", "", true)) != 3 {
		t.Fatal("cooldown not applied")
	}
}
