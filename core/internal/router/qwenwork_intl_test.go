package router

import (
	"testing"

	"buddy-gateway/internal/config"
)

func TestParseModelPrefixQwenWorkIntl(t *testing.T) {
	for _, raw := range []string{"qwi/qwork-auto", "qwi:qwork-auto", "qwenwork-intl/qwork-auto"} {
		product, model := ParseModelPrefix(raw)
		if product != config.ProductQwenWorkIntl {
			t.Errorf("ParseModelPrefix(%q) product = %q, want %q", raw, product, config.ProductQwenWorkIntl)
		}
		if model != "qwork-auto" {
			t.Errorf("ParseModelPrefix(%q) model = %q", raw, model)
		}
	}
	// Domestic prefixes must still map to the domestic product.
	if p, _ := ParseModelPrefix("qw/qwen4-max"); p != config.ProductQwenWork {
		t.Errorf("qw/ prefix = %q, want %q", p, config.ProductQwenWork)
	}
}

func TestChannelModelsForQwenWorkIntlIsIsolated(t *testing.T) {
	store, err := config.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r := New(store, nil, nil)
	if _, err := r.Store.UpsertAccount(config.Account{
		ID: "intl1", Product: config.ProductQwenWorkIntl, Site: config.SiteGlobal, Enabled: true,
		BearerToken: "t", UserID: "u",
		Models: []config.ModelInfo{{ID: "qwork-auto", UpstreamID: "qwork-auto", Name: "Standard", Product: config.ProductQwenWorkIntl, Site: config.SiteGlobal, Category: "chat"}},
	}); err != nil {
		t.Fatal(err)
	}
	group := r.ChannelModelsFor(config.ProductQwenWorkIntl)
	if len(group.Chat) != 1 || group.Chat[0].ID != "qwork-auto" {
		t.Fatalf("intl channel models = %+v", group.Chat)
	}
	dom := r.ChannelModelsFor(config.ProductQwenWork)
	if len(dom.Chat) != 0 {
		t.Fatalf("domestic channel must not include international models: %+v", dom.Chat)
	}
}

func TestQwenDomesticLegacyAliasStillResolves(t *testing.T) {
	acc := config.Account{
		ID: "dom1", Product: config.ProductQwenWork, Site: config.SiteDomestic, Enabled: true, BearerToken: "t",
		Models: []config.ModelInfo{
			{ID: "flash", UpstreamID: "flash", Name: "标准", Product: config.ProductQwenWork, Site: config.SiteDomestic, Category: "chat"},
			{ID: "pro", UpstreamID: "pro", Name: "高级", Product: config.ProductQwenWork, Site: config.SiteDomestic, Category: "chat"},
			{ID: "glm-5.4", UpstreamID: "glm-5.4", Name: "GLM-5.4", Product: config.ProductQwenWork, Site: config.SiteDomestic, Category: "chat"},
		},
	}
	// Legacy aliases resolve to the live tier key.
	for in, want := range map[string]string{
		"qwenwork-standard": "flash",
		"qwenwork-advanced": "pro",
		"qwenwork-ultimate": "pro",
		"qwenwork-lite":     "flash",
	} {
		m, ok := findAccountModel(acc, in)
		if !ok || m.ID != want {
			t.Errorf("findAccountModel(%q) = %+v ok=%v, want %q", in, m, ok, want)
		}
	}
	// Real live IDs resolve directly.
	if m, ok := findAccountModel(acc, "glm-5.4"); !ok || m.ID != "glm-5.4" {
		t.Errorf("live id glm-5.4 not found: %+v ok=%v", m, ok)
	}
	// Unknown IDs still fail.
	if _, ok := findAccountModel(acc, "totally-unknown"); ok {
		t.Error("unknown id should not resolve")
	}
	// Aliases must not apply to other channels.
	acc2 := acc
	acc2.Product = config.ProductWorkBuddy
	if _, ok := findAccountModel(acc2, "qwenwork-standard"); ok {
		t.Error("alias leaked into a non-qwenwork product")
	}
}
