package upstream

import (
	"fmt"
	"strings"

	"buddy-gateway/internal/config"
)

// ---------------------------------------------------------------------------
// QwenWork model catalog
//
// QwenWork exposes tiers ("档位") rather than a conventional model list, and
// its catalog endpoint requires a signed request. The official client ships a
// fixed tier enum, so the gateway mirrors that list here. Availability per
// account is still discovered by probing (see router.ProbeModels).
//
// The upstream tier is selected by the X-Model-Key header, so UpstreamID and
// ID are identical: the public name is the tier key.
// ---------------------------------------------------------------------------

type qwenTier struct {
	id          string
	name        string
	description string
	context     int
	output      int
	// upstream is the real tier key sent in X-Model-Key. It differs from id
	// for the friendly "qwenwork-*" aliases, which upstream rejects with 403.
	upstream string
}

// qwenTiers lists the tiers the official client 2.1.0 exposes. Tiers not
// included in a given plan are reported by the probe as unavailable rather
// than being hidden here, so the UI can show them as "不支持或无权".
//
// UpstreamID is the real tier key sent in X-Model-Key. The friendly
// "qwenwork-*" names are display aliases: upstream rejects them with 403, so
// they must be mapped to the short keys the gateway actually accepts.
var qwenTiers = []qwenTier{
	{"qwen4-max", "Qwen4-Max", "千问最新旗舰模型，深度思考推理", 1048576, 65536, "qwen4-max"},
	{"qwen4-max-preview", "Qwen4-Max (预览)", "Qwen4-Max 预览档", 1048576, 65536, "qwen4-max"},
	{"qwen3.8-max-preview", "Qwen3.8-Max (预览)", "Qwen3.8-Max 预览档", 1048576, 65536, "qwen3.8-max-preview"},
	{"qwenwork-ultimate", "千问办公 · 旗舰", "旗舰档，复杂任务与长程推理", 131072, 32000, "flagship"},
	{"qwenwork-advanced", "千问办公 · 高级", "高级档，日常主力", 131072, 32000, "pro"},
	{"qwenwork-standard", "千问办公 · 标准", "标准档，快速响应", 131072, 32000, "flash"},
	{"qwenwork-lite", "千问办公 · 轻量", "轻量档，成本最低", 131072, 32000, "lite"},
	{"deepseek-v4-pro", "DeepSeek V4 Pro", "DeepSeek 旗舰推理模型", 131072, 32000, "deepseek-v4-pro"},
	{"deepseek-v4-flash", "DeepSeek V4 Flash", "DeepSeek 快速档", 131072, 32000, "deepseek-flash"},
	{"deepseek-flash", "DeepSeek Flash", "DeepSeek 快速档（别名）", 131072, 32000, "deepseek-flash"},
	{"glm-5.3", "GLM-5.3", "智谱 GLM 旗舰模型", 131072, 32000, "glm-5.3"},
	{"glm-5.3-flash", "GLM-5.3-Flash", "智谱 GLM 快速档", 131072, 32000, "glm-5.3-flash"},
	{"kimi-k3.1-pro", "Kimi-K3.1-Pro", "Moonshot Kimi 专业档", 131072, 32000, "kimi-k3.1-pro"},
	{"minimax-m3.1-flash", "MiniMax-M3.1-Flash", "MiniMax 快速档", 131072, 32000, "minimax-m3.1-flash"},
}

// qwenResolveTier maps a public model ID to the real tier key that
// X-Model-Key requires. Unknown IDs are passed through unchanged so the
// upstream can answer with its own error rather than the gateway guessing.
func qwenResolveTier(model string) string {
	model = strings.TrimSpace(model)
	if model == "" {
		return "flash"
	}
	for _, t := range qwenTiers {
		if strings.EqualFold(t.id, model) {
			return t.upstream
		}
	}
	return model
}

// FetchQwenModels returns the static tier catalog for a QwenWork account.
func (c *Client) FetchQwenModels(acc config.Account) ([]config.ModelInfo, string, error) {
	if strings.TrimSpace(acc.BearerToken) == "" {
		return nil, "no_credentials", fmt.Errorf("missing access token")
	}
	product := config.ProductQwenWork
	site := config.SiteDomestic
	models := make([]config.ModelInfo, 0, len(qwenTiers))
	for _, t := range qwenTiers {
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
			SupportsReasoning: true,
			// QwenWork tiers always think unless reasoning is explicitly
			// disabled, so they are not "only reasoning": the gateway can turn
			// it off by sending reasoning_effort=none.
			OnlyReasoning: false,
			Category:      "chat",
		})
	}
	return models, "qwenwork_tiers", nil
}
