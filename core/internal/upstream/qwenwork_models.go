package upstream

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"buddy-gateway/internal/config"
)

// ---------------------------------------------------------------------------
// QwenWork model catalog
//
// Both QwenWork sites expose tiers ("档位") via a signed model-list endpoint,
// GET /algo/api/v2/model/list?Encode=1, returning the account's catalog under
// the `qwork` scene. We read it live on every account sync and use the
// upstream's own id, display name, description, vision/reasoning flags and
// default context window. A static table is kept only as a fallback for when
// the live request fails.
//
// Each tier is a routing pool, not a single base model, and `price_factor`
// is a credit multiplier (not a "free" flag): none of the tiers are marked
// free. Availability per account is discovered by probing.
//
// The upstream tier is selected by the X-Model-Key header. For the live
// catalog the public ID and UpstreamID are the same upstream key.
// ---------------------------------------------------------------------------

type qwenTier struct {
	id          string
	name        string
	description string
	context     int
	output      int
	// upstream is the real tier key sent in X-Model-Key. It differs from id
	// only for legacy domestic aliases we still accept for compatibility.
	upstream string
}

// qwenIntlTiers is the static fallback for the international site (its live
// catalog currently returns exactly these three tiers). Context defaults are
// 1M/1M/900K and is_reasoning is false, matching the live response.
var qwenIntlTiers = []qwenTier{
	{"qwork-auto", "Standard｜Qwen3.8-Flash", "Cost efficient for everyday tasks", 1000000, qwenMaxTokens, "qwork-auto"},
	{"qwork-advanced", "Pro", "Balanced performance for complex tasks", 1000000, qwenMaxTokens, "qwork-advanced"},
	{"qwork-ultimate", "Flagship", "Most capable for demanding tasks", 900000, qwenMaxTokens, "qwork-ultimate"},
}

// qwenDomesticTiers is the static fallback for the domestic site, mirroring
// the live `qwork` catalog measured 2026-12-26 (16 tiers; default context
// windows are 1M except minimax-m4 500K and kimi-k3.2-flash 999,963).
var qwenDomesticTiers = []qwenTier{
	{"flash", "标准", "极速全能，秒杀日常任务", 1000000, qwenMaxTokens, "flash"},
	{"pro", "高级", "性能均衡，擅长复杂任务", 1000000, qwenMaxTokens, "pro"},
	{"qwen4-max", "Qwen4-Max", "强大出众，适合大型任务", 1000000, qwenMaxTokens, "qwen4-max"},
	{"qwen3.8-max-preview", "Qwen3.8-Max", "全维旗舰，驾驭高难任务", 1000000, qwenMaxTokens, "qwen3.8-max-preview"},
	{"qwen3.8-flash", "Qwen3.8-Flash", "轻量高效，适合高频任务", 1000000, qwenMaxTokens, "qwen3.8-flash"},
	{"kimi-k3.2-flash", "Kimi-K3.2-Flash", "更快、更省，适合高频任务", 999963, qwenMaxTokens, "kimi-k3.2-flash"},
	{"minimax-m4", "MiniMax-M4", "覆盖实时对话、复杂 Agent 与重度编", 500000, qwenMaxTokens, "minimax-m4"},
	{"step-5", "Step-5", "多模态，擅长 CLI、深研与编程", 1000000, qwenMaxTokens, "step-5"},
	{"glm-5.4", "GLM-5.4", "擅长编程，适合多步骤和视觉任务", 1000000, qwenMaxTokens, "glm-5.4"},
	{"ling-3.1-flash", "Ling-3.1-Flash", "长程推理，擅长办公与编程", 1000000, qwenMaxTokens, "ling-3.1-flash"},
	{"deepseek-flash", "DeepSeek-V4.1-Flash", "视觉推理，擅长编程与智能体任务", 1000000, qwenMaxTokens, "deepseek-flash"},
	{"deepseek-v4-pro", "Deepseek-V4-Pro", "深度推理，擅长数理与编程", 1000000, qwenMaxTokens, "deepseek-v4-pro"},
	{"glm-5.3", "GLM-5.3", "百万上下文，擅长工程与 Agent", 1000000, qwenMaxTokens, "glm-5.3"},
	{"glm-5.3-flash", "GLM-5.3-Flash", "轻量多模态，擅长视觉编程", 1000000, qwenMaxTokens, "glm-5.3-flash"},
	{"kimi-k3.1-pro", "Kimi-K3.1-Pro", "长上下文，擅长前端与深研", 1000000, qwenMaxTokens, "kimi-k3.1-pro"},
	{"minimax-m3.1-flash", "MiniMax-M3.1-Flash", "多模态，擅长办公、Agent 与编程", 1000000, qwenMaxTokens, "minimax-m3.1-flash"},
}

// qwenLegacyAliases maps old domestic public IDs to their current upstream
// key, so existing clients that still request e.g. "qwenwork-standard" keep
// working after the switch to the live catalog.
var qwenLegacyAliases = map[string]string{
	"qwenwork-ultimate": "pro",
	"qwenwork-advanced": "pro",
	"qwenwork-standard": "flash",
	"qwenwork-lite":     "flash",
	"qwen4-max-preview": "qwen4-max",
	"deepseek-v4-flash": "deepseek-flash",
	"deepseek-flash":    "deepseek-flash",
}

// qwenResolveTier maps a public model ID to the real tier key that
// X-Model-Key requires, for the domestic site. Unknown IDs are passed through
// unchanged so the upstream can answer with its own error.
func qwenResolveTier(model string) string {
	model = strings.TrimSpace(model)
	if model == "" {
		return "flash"
	}
	for _, t := range qwenDomesticTiers {
		if strings.EqualFold(t.id, model) || strings.EqualFold(t.upstream, model) {
			return t.upstream
		}
	}
	if mapped, ok := qwenLegacyAliases[strings.ToLower(model)]; ok {
		return mapped
	}
	return model
}

// QwenResolveLegacyAlias maps a legacy domestic public model ID (such as
// "qwenwork-standard" or "qwenwork-ultimate") to the tier key the live
// upstream catalog uses. It returns "" when model is not a known alias.
func QwenResolveLegacyAlias(model string) string {
	if mapped, ok := qwenLegacyAliases[strings.ToLower(strings.TrimSpace(model))]; ok {
		return mapped
	}
	return ""
}

// qwenResolveTierForProduct resolves the tier key against the product's own
// catalog (the two sites use different tier IDs).
func qwenResolveTierForProduct(product, model string) string {
	model = strings.TrimSpace(model)
	if config.NormalizeProduct(product) != config.ProductQwenWorkIntl {
		return qwenResolveTier(model)
	}
	if model == "" {
		return "qwork-auto"
	}
	for _, t := range qwenIntlTiers {
		if strings.EqualFold(t.id, model) || strings.EqualFold(t.upstream, model) {
			return t.upstream
		}
	}
	return model
}

// FetchQwenModels returns the model/tier catalog for a QwenWork account.
// Both sites read the signed live catalog and fall back to the static table
// matching that site on failure.
func (c *Client) FetchQwenModels(ctx context.Context, acc config.Account) ([]config.ModelInfo, string, error) {
	if strings.TrimSpace(acc.BearerToken) == "" {
		return nil, "no_credentials", fmt.Errorf("missing access token")
	}
	product := config.NormalizeProduct(acc.Product)
	if product == config.ProductQwenWorkIntl {
		if models, err := c.fetchQwenLiveModels(ctx, acc, config.ProductQwenWorkIntl, config.SiteGlobal); err == nil && len(models) > 0 {
			return models, "qwenwork_intl_catalog", nil
		}
		return qwenStaticModels(config.ProductQwenWorkIntl, config.SiteGlobal, qwenIntlTiers), "qwenwork_intl_tiers", nil
	}
	if models, err := c.fetchQwenLiveModels(ctx, acc, config.ProductQwenWork, config.SiteDomestic); err == nil && len(models) > 0 {
		return models, "qwenwork_catalog", nil
	}
	return qwenStaticModels(config.ProductQwenWork, config.SiteDomestic, qwenDomesticTiers), "qwenwork_tiers", nil
}

func qwenStaticModels(product, site string, tiers []qwenTier) []config.ModelInfo {
	models := make([]config.ModelInfo, 0, len(tiers))
	for _, t := range tiers {
		models = append(models, config.ModelInfo{
			ID:                t.id,
			UpstreamID:        t.upstream,
			Name:              t.name,
			Product:           product,
			Site:              site,
			Free:              false,
			Description:       t.description,
			MaxInputTokens:    t.context,
			MaxOutputTokens:   t.output,
			SupportsImages:    true,
			SupportsTools:     true,
			SupportsReasoning: product == config.ProductQwenWork,
			OnlyReasoning:     false,
			Category:          "chat",
		})
	}
	return models
}

const qwenModelListPath = "/algo/api/v2/model/list?Encode=1"

// fetchQwenLiveModels performs the signed model-list request against the
// site gateway and maps the `qwork` scene entries to ModelInfo.
func (c *Client) fetchQwenLiveModels(parent context.Context, acc config.Account, product, site string) ([]config.ModelInfo, error) {
	base := qwenGatewayFor(product)
	mat, err := qwenBuildMaterial(acc)
	if err != nil {
		return nil, fmt.Errorf("qwenwork sign: %w", err)
	}
	ts := time.Now().Unix()
	reqID := config.RandomHex(16)
	pathNoQuery := "/algo/api/v2/model/list"
	auth := qwenAuthHeaders(mat, "", pathNoQuery, ts, reqID)

	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+qwenModelListPath, nil)
	if err != nil {
		return nil, err
	}
	for k, v := range auth {
		req.Header.Set(k, v)
	}
	version, release := qwenClientVersions(product)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "QwenWork/"+version)
	req.Header.Set("X-QwenWork-Version", version)
	req.Header.Set("X-QwenWork-Release-Version", release)
	req.Header.Set("X-QwenWork-Channel", "stable")
	req.Header.Set("X-Request-Id", reqID)
	req.Header.Set("Cosy-Version", version)
	req.Header.Set("Cosy-ClientType", "6")
	req.Header.Set("Cosy-Business-Product", "qoder_work")
	req.Header.Set("Cosy-Business-Type", "agent")
	req.Header.Set("Cosy-Scene", "qwork")
	req.Header.Set("Login-Version", "v2")

	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 512<<10))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet := strings.TrimSpace(string(body))
		if len(snippet) > 200 {
			snippet = snippet[:200] + "..."
		}
		return nil, fmt.Errorf("model list HTTP %d: %s", resp.StatusCode, snippet)
	}
	var payload struct {
		Qwork []struct {
			Key           string         `json:"key"`
			DisplayName   string         `json:"display_name"`
			Description   string         `json:"description"`
			IsVL          bool           `json:"is_vl"`
			IsReasoning   bool           `json:"is_reasoning"`
			MaxInput      int            `json:"max_input_tokens"`
			ContextConfig map[string]any `json:"context_config"`
		} `json:"qwork"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("parse model list: %w", err)
	}
	models := make([]config.ModelInfo, 0, len(payload.Qwork))
	for _, m := range payload.Qwork {
		key := strings.TrimSpace(m.Key)
		if key == "" {
			continue
		}
		// Do NOT filter on `enable`: the upstream returns it as the desktop
		// client's per-user toggle (seen false for every tier even while the
		// tiers are callable). Catalog membership is decided by the gateway's
		// returned list; availability per account is discovered by probing.
		name := strings.TrimSpace(m.DisplayName)
		if name == "" {
			name = key
		}
		ctxLen := m.MaxInput
		if c := qwenDefaultContext(m.ContextConfig, ctxLen); c > 0 {
			ctxLen = c
		}
		if ctxLen <= 0 {
			ctxLen = 200000
		}
		models = append(models, config.ModelInfo{
			ID:                key,
			UpstreamID:        key,
			Name:              name,
			Product:           product,
			Site:              site,
			Free:              false,
			Description:       strings.TrimSpace(m.Description),
			MaxInputTokens:    ctxLen,
			MaxOutputTokens:   qwenMaxTokens,
			SupportsImages:    m.IsVL,
			SupportsTools:     true,
			SupportsReasoning: m.IsReasoning,
			OnlyReasoning:     false,
			Category:          "chat",
		})
	}
	if len(models) == 0 {
		return nil, fmt.Errorf("empty qwork catalog")
	}
	return models, nil
}

// qwenDefaultContext picks the default context window from an upstream
// context_config map (e.g. {"200K":{...},"400K":{...},"1M":{"token_count":1000000,"is_default":true}}).
func qwenDefaultContext(cfg map[string]any, fallback int) int {
	if len(cfg) == 0 {
		return fallback
	}
	best := 0
	for _, raw := range cfg {
		entry, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		tc := int(asFloat(entry["token_count"]))
		if tc > best {
			best = tc
		}
		if isDefault, _ := entry["is_default"].(bool); isDefault {
			if tc > 0 {
				return tc
			}
		}
	}
	if best > 0 {
		return best
	}
	return fallback
}
