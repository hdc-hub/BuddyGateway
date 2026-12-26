package config

import (
	"path/filepath"
	"testing"
)

func TestSaveLoginIdentityAndPersistence(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	incoming := Account{Product: ProductCodeBuddy, Site: SiteGlobal, Label: "personal", UserID: "one", Enabled: true}
	first, created, err := store.SaveLogin(incoming, false)
	if err != nil || !created {
		t.Fatalf("new account: %v", err)
	}
	incoming.Label = "shared name"
	same, created, err := store.SaveLogin(incoming, true)
	if err != nil || created || same.ID != first.ID || same.Label != "personal" || same.CreatedAt != first.CreatedAt {
		t.Fatal("duplicate login did not retain the original identity")
	}
	incoming.UserID = "two"
	second, created, err := store.SaveLogin(incoming, true)
	if err != nil || !created || second.ID == first.ID {
		t.Fatal("second identity was merged")
	}
	incoming.Product = ProductWorkBuddy
	incoming.Site = SiteDomestic
	_, created, err = store.SaveLogin(incoming, true)
	if err != nil || !created {
		t.Fatal("cross-channel identity was merged")
	}
	reloaded, err := NewStore(dir)
	if err != nil || len(reloaded.Accounts()) != 3 {
		t.Fatal("wrong persisted account count")
	}
	reloaded.accountsPath = filepath.Join(dir, "missing", "accounts.json")
	incoming.UserID = "three"
	_, created, err = reloaded.SaveLogin(incoming, true)
	if err == nil || created || len(reloaded.Accounts()) != 3 {
		t.Fatal("failed login appeared in the account list")
	}
}
