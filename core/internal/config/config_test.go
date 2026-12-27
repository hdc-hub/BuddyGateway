package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestIsKnownProduct(t *testing.T) {
	for _, valid := range []string{"workbuddy", "wb", "codebuddy", "cb", "workbuddy-ai", "qwenwork", "qw", " WorkBuddy "} {
		if !IsKnownProduct(valid) {
			t.Errorf("IsKnownProduct(%q) = false, want true", valid)
		}
	}
	for _, invalid := range []string{"", "unknown", "openai", "claude"} {
		if IsKnownProduct(invalid) {
			t.Errorf("IsKnownProduct(%q) = true, want false", invalid)
		}
	}
}

func TestStorePreservesCorruptConfig(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	corrupt := `{"port": 8787, "workbuddyApiKey": "keep-me",`
	if err := os.WriteFile(cfgPath, []byte(corrupt), 0o600); err != nil {
		t.Fatalf("write corrupt config: %v", err)
	}
	if _, err := NewStore(dir); err == nil {
		t.Fatal("expected NewStore to fail on corrupt config.json")
	}
	got, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read back config: %v", err)
	}
	if string(got) != corrupt {
		t.Fatalf("corrupt config.json was modified: got %q, want %q", string(got), corrupt)
	}
}

func TestClearProductModelStatuses(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	if _, err := store.UpsertAccount(Account{ID: "wb1", Product: ProductWorkBuddy, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpsertAccount(Account{ID: "cb1", Product: ProductCodeBuddy, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetModelStatus("wb1", "glm-5.4", ModelStatus{Available: true, Reason: "ok", CheckedAt: 1}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetModelStatus("cb1", "gpt-5.6-sol", ModelStatus{Available: true, Reason: "ok", CheckedAt: 1}); err != nil {
		t.Fatal(err)
	}
	if err := store.ClearProductModelStatuses(ProductWorkBuddy); err != nil {
		t.Fatal(err)
	}
	if st := store.ModelStatusFor("wb1", "glm-5.4"); st.CheckedAt != 0 {
		t.Fatalf("expected wb1 probe status cleared, got %+v", st)
	}
	if st := store.ModelStatusFor("cb1", "gpt-5.6-sol"); !st.Available {
		t.Fatalf("expected cb1 probe status preserved, got %+v", st)
	}
}

func TestFailedDeleteAndClearAreAtomic(t *testing.T) {
	s, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.UpsertAccount(Account{ID: "a", Product: "workbuddy"})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.SetModelStatus("a", "m", ModelStatus{Available: true}); err != nil {
		t.Fatal(err)
	}
	s.accountsPath = s.dir
	s.statusPath = s.dir
	if _, err = s.DeleteAccount("a"); err == nil {
		t.Fatal("expected write failure")
	}
	if _, ok := s.GetAccount("a"); !ok {
		t.Fatal("account removed in memory")
	}
	if err = s.ClearProductModelStatuses("workbuddy"); err == nil || !s.ModelStatusFor("a", "m").Available {
		t.Fatal("probe cleared in memory")
	}
}

func TestQwenWorkIntlProduct(t *testing.T) {
	for _, alias := range []string{"qwenwork-intl", "qwenwork_intl", "qwi", "QwenWork-Intl"} {
		if !IsKnownProduct(alias) {
			t.Errorf("IsKnownProduct(%q) = false, want true", alias)
		}
		if got := NormalizeProduct(alias); got != ProductQwenWorkIntl {
			t.Errorf("NormalizeProduct(%q) = %q, want %q", alias, got, ProductQwenWorkIntl)
		}
	}
	if got := NormalizeProduct("qwenwork"); got != ProductQwenWork {
		t.Fatalf("domestic qwenwork alias broke: %q", got)
	}
	if got := ProductLabel(ProductQwenWorkIntl); got != "QwenWork 国际" {
		t.Fatalf("ProductLabel(qwenwork-intl) = %q", got)
	}
	if got := DefaultSiteForProduct(ProductQwenWorkIntl); got != SiteGlobal {
		t.Fatalf("DefaultSiteForProduct(qwenwork-intl) = %q, want global", got)
	}
	if got := DefaultSiteForProduct(ProductQwenWork); got != SiteDomestic {
		t.Fatalf("DefaultSiteForProduct(qwenwork) = %q, want domestic", got)
	}
	found := false
	for _, p := range AllProducts {
		if p == ProductQwenWorkIntl {
			found = true
		}
	}
	if !found {
		t.Fatalf("AllProducts missing %q: %v", ProductQwenWorkIntl, AllProducts)
	}
}

func TestQwenWorkIntlAPIKeyMigration(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	// Simulate an older config.json written before the international channel existed.
	old := `{"host":"127.0.0.1","port":8787,"workbuddyApiKey":"wb-key","workbuddyAiApiKey":"ai-key","qwenworkApiKey":"qw-key","requireApiKey":true,"desensitize":true,"routeOverrides":{}}`
	if err := os.WriteFile(cfgPath, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cfg := store.Config()
	if cfg.QwenWorkIntlAPIKey == "" {
		t.Fatal("expected migration to generate a dedicated qwenwork-intl API key")
	}
	if cfg.QwenWorkIntlAPIKey == cfg.QwenWorkAPIKey || cfg.QwenWorkIntlAPIKey == cfg.WorkBuddyAPIKey {
		t.Fatal("qwenwork-intl key must be distinct from other channels")
	}
	if got := cfg.KeyForProduct(ProductQwenWorkIntl); got != cfg.QwenWorkIntlAPIKey {
		t.Fatalf("KeyForProduct(qwenwork-intl) = %q, want %q", got, cfg.QwenWorkIntlAPIKey)
	}
	if cfg.WorkBuddyAPIKey != "wb-key" || cfg.QwenWorkAPIKey != "qw-key" {
		t.Fatal("existing channel keys must be preserved")
	}
	// Reloading must be stable (no regeneration on every start).
	store2, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if store2.Config().QwenWorkIntlAPIKey != cfg.QwenWorkIntlAPIKey {
		t.Fatal("qwenwork-intl key changed across restart")
	}
}
