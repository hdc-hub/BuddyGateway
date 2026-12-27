package config

import "testing"

func TestReloginRetainsSettingsAndBalance(t *testing.T) {
	s, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	zero := 0.0
	a := Account{ID: "old", UserID: "one", Product: ProductQwenWork, Label: "custom", Enabled: false, Credits: CreditsSnapshot{Remaining: &zero, LastError: "offline"}, Models: []ModelInfo{{MaxOutputTokens: 65536}}}
	if !a.Exhausted() {
		t.Fatal("lost exhaustion on lookup failure")
	}
	if _, _, err = s.SaveLogin(a, true); err != nil {
		t.Fatal(err)
	}
	b, created, err := s.SaveLogin(Account{UserID: "one", Product: a.Product, Enabled: true}, true)
	if err != nil || created || b.Enabled || b.ID != a.ID || b.Label != a.Label || !b.Exhausted() || b.LoginGeneration != 1 {
		t.Fatalf("duplicate login failed %v", err)
	}
	s, err = NewStore(s.DataDir())
	if err != nil {
		t.Fatal(err)
	}
	if s.Accounts()[0].Models[0].MaxOutputTokens != 32000 {
		t.Fatal("legacy catalog output limit")
	}
}
