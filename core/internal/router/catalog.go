package router

import (
	"regexp"
	"strings"
	"time"

	"buddy-gateway/internal/config"
)

// staticExcluded matches upstream catalog entries that are NOT usable as chat
// models: internal completion/rewrite models, tiny local models, legacy aliases,
// vendor alias placeholders, and tiers this account type cannot call at all
// (gpt-5.6 returns 11158 for personal_free_user). Requests to these return
// 11102/11158 or aren't chat.
var staticExcluded = regexp.MustCompile(
	`(?i)^(codewise-|completion-|.*-taco-completion$|hunyuan-3b$|hunyuan-7b|wb-lite$|auto$|default$|default-model$|default-1\.[0-9]+$|quick-answer$|gpt-5\.6-.*$)`,
)

// IsStaticExcluded reports whether a catalog model is unusable as a chat model.
func IsStaticExcluded(id string) bool {
	return staticExcluded.MatchString(strings.TrimSpace(id))
}

// codebuddyAllowlist pins the WorkBuddy AI (international) channel to its two
// free chat models. Everything else on that channel is paid or rejected for
// this account type (e.g. gpt-5.6 returns 11158), so it is excluded from the
// chat catalog entirely. Media models are unaffected.
var codebuddyAllowlist = map[string]bool{
	"hy4flash-free":       true,
	"deepseek-v4.1-flash": true,
}

// IsExcludedForProduct reports whether a model is excluded on a channel: the
// global static rules, or the WorkBuddy AI chat allowlist.
func IsExcludedForProduct(product string, m config.ModelInfo) bool {
	if IsStaticExcluded(m.ID) {
		return true
	}
	if IsMediaModel(m) {
		return false
	}
	if config.NormalizeProduct(product) == config.ProductCodeBuddy &&
		!codebuddyAllowlist[strings.TrimSpace(m.ID)] {
		return true
	}
	return false
}

// IsMediaModel reports whether a model belongs to the folded media group.
func IsMediaModel(m config.ModelInfo) bool {
	return m.Category == "image" || m.Category == "video"
}

const probeTTL = 24 * time.Hour

// otherChannelIDs returns the set of model IDs present on the other channels.
// With three channels there is no single "other", so it collects every channel
// except the requested one. The UI uses this to mark models that are also
// reachable elsewhere.
func (r *Router) otherChannelIDs(product string) map[string]bool {
	current := config.NormalizeProduct(product)
	set := map[string]bool{}
	for _, acc := range r.Store.Accounts() {
		if !acc.Enabled || acc.Product == "" || acc.Product == current {
			continue
		}
		for _, m := range acc.Models {
			set[m.ID] = true
		}
	}
	return set
}

// ChannelModelsFor builds the grouped, availability-filtered model list for one
// channel. Static filtering is automatic; probe results mark "unavailable" chat
// models. Media models always appear in their own folded group.
func (r *Router) ChannelModelsFor(product string) config.ChannelModels {
	product = config.NormalizeProduct(product)
	statuses := r.Store.ModelStatuses()
	otherIDs := r.otherChannelIDs(product)
	out := config.ChannelModels{
		Product:     product,
		Chat:        []config.ModelView{},
		Media:       []config.ModelView{},
		Unavailable: []config.ModelView{},
	}
	nowMs := time.Now().UnixMilli()

	seen := map[string]bool{}
	for _, acc := range r.Store.Accounts() {
		if !acc.Enabled || acc.Product != product {
			continue
		}
		for _, m := range acc.Models {
			if seen[m.ID] {
				continue
			}
			seen[m.ID] = true

			view := config.ModelView{
				ModelInfo:   m,
				Status:      "unprobed",
				StatusText:  "未探测",
				AlsoOnOther: otherIDs[m.ID],
			}
			st := statuses[acc.ID][m.ID]
			if st.CheckedAt > 0 && nowMs-st.CheckedAt < int64(probeTTL.Milliseconds()) {
				view.Status, view.StatusText = probeDisplay(st)
			}

			if IsMediaModel(m) {
				out.Media = append(out.Media, view)
				continue
			}
			if IsExcludedForProduct(product, m) {
				out.StaticExcluded++
				continue
			}
			if view.Status == "unavailable" {
				out.Unavailable = append(out.Unavailable, view)
			} else {
				out.Chat = append(out.Chat, view)
			}
		}
	}

	out.ChatTotal = len(out.Chat)
	out.MediaTotal = len(out.Media)
	out.UnavailableN = len(out.Unavailable)
	return out
}

func probeDisplay(st config.ModelStatus) (string, string) {
	if st.Available {
		return "ok", "可用"
	}
	switch st.Reason {
	case "rate_limited":
		return "transient", "限流（临时）"
	case "network":
		return "transient", "网络异常（临时）"
	case "quota":
		return "unavailable", "额度/权限不足"
	case "unsupported", "not_found", "static_excluded":
		return "unavailable", "不支持或无权"
	default:
		return "unavailable", "不可用"
	}
}
