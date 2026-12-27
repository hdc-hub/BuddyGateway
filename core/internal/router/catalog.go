package router

import (
	"regexp"
	"strings"
	"time"

	"buddy-gateway/internal/config"
)

// staticExcluded matches upstream catalog entries that are NOT usable as chat
// models: internal completion/rewrite models, tiny local models, legacy aliases,
// and vendor alias placeholders. Requests to these return 11102 or aren't chat.
var staticExcluded = regexp.MustCompile(
	`(?i)^(codewise-|completion-|.*-taco-completion$|hunyuan-3b$|hunyuan-7b|wb-lite$|auto$|default$|default-model$|default-1\.[0-9]+$|quick-answer$)`,
)

// IsStaticExcluded reports whether a catalog model is unusable as a chat model.
func IsStaticExcluded(id string) bool {
	return staticExcluded.MatchString(strings.TrimSpace(id))
}

// IsExcludedForProduct reports whether a model is excluded on a channel.
func IsExcludedForProduct(_ string, m config.ModelInfo) bool {
	if IsMediaModel(m) {
		return false
	}
	return IsStaticExcluded(m.ID)
}

// IsMediaModel reports whether a model belongs to the folded media group.
func IsMediaModel(m config.ModelInfo) bool {
	return m.Category == "image" || m.Category == "video"
}

const probeTTL = 24 * time.Hour

// Use the same eligibility rules for listing and routing. Temporary failures
// rank below unknown accounts, and a healthy account wins regardless of order.
func availability(a config.Account, m config.ModelInfo, st config.ModelStatus, now int64) (string, string) {
	if !a.Enabled {
		return "unavailable", "已停用"
	}
	if a.Health(now) == "login" {
		return "unavailable", "需重新登录"
	}
	if a.CooldownUntil > now || a.ModelCooldowns[m.ID] > now {
		return "unavailable", "冷却中"
	}
	if strings.TrimSpace(a.BearerToken) == "" {
		return "unavailable", "未登录"
	}
	free := m.Free || (m.CreditMultiplier != nil && *m.CreditMultiplier == 0)
	if !free && a.Exhausted() {
		return "unavailable", "额度不足"
	}
	if st.Reason == "quota" && (free || a.Credits.UpdatedAt > st.CheckedAt && a.Credits.Remaining != nil && *a.Credits.Remaining > 0) {
		return "unprobed", "额度已更新"
	}
	if st.CheckedAt > 0 && now-st.CheckedAt < probeTTL.Milliseconds() {
		return probeDisplay(st)
	}
	return "unprobed", "未探测"
}

func statusRank(status string) int {
	switch status {
	case "ok":
		return 3
	case "unprobed":
		return 2
	case "transient":
		return 1
	}
	return 0
}

func (r *Router) ChannelModelsFor(product string) config.ChannelModels {
	return r.snapshot().groups[config.NormalizeProduct(product)]
}

// ChannelCounts is a compact status snapshot. Polling the menu bar does
// not need to construct ModelViews or compare model IDs across products.
type ChannelCounts struct {
	Accounts, Chat, Media, Excluded int
}

func (r *Router) ChannelCounts() map[string]*ChannelCounts {
	const (
		excluded = 1
		media    = 2
		chat     = 3
	)
	counts := map[string]*ChannelCounts{}
	categories := map[string]map[string]int{}
	for _, product := range config.AllProducts {
		counts[product] = &ChannelCounts{}
		categories[product] = map[string]int{}
	}
	statuses := r.Store.ModelStatuses()
	now := time.Now().UnixMilli()
	for _, acc := range r.Store.Accounts() {
		counts[acc.Product].Accounts++
		if !acc.Enabled {
			continue
		}
		models := categories[acc.Product]
		for _, m := range acc.Models {
			if models[m.ID] == chat {
				continue
			}
			category := excluded
			if IsMediaModel(m) {
				if status, _ := availability(acc, m, config.ModelStatus{}, now); status != "unavailable" {
					category = media
				}
			} else if !IsExcludedForProduct(acc.Product, m) {
				status, _ := availability(acc, m, statuses[acc.ID][m.ID], now)
				if status != "unavailable" {
					category = chat
				}
			}
			models[m.ID] = max(models[m.ID], category)
		}
	}
	for product, models := range categories {
		c := counts[product]
		for _, category := range models {
			switch category {
			case chat:
				c.Chat++
			case media:
				c.Media++
			case excluded:
				c.Excluded++
			}
		}
	}
	return counts
}

// Treat published snapshots as immutable. Expire at the next eligibility change.
type catalogCache struct {
	rev        uint64
	until      int64
	groups     map[string]config.ChannelModels
	individual map[string]map[string]config.ChannelModels
	statuses   map[string]map[string]config.ModelStatus
}

func (r *Router) snapshot() *catalogCache {
	r.cacheMu.Lock()
	defer r.cacheMu.Unlock()
	rev := r.Store.CatalogRevision()
	now := time.Now().UnixMilli()
	if c := r.catalog; c != nil && c.rev == rev && now < c.until {
		return c
	}
	accounts := r.Store.Accounts()
	c := &catalogCache{rev: rev, until: now + 60000, statuses: r.Store.ModelStatuses(), groups: map[string]config.ChannelModels{}, individual: map[string]map[string]config.ChannelModels{}}
	expire := func(t int64) {
		if t > now && t < c.until {
			c.until = t
		}
	}
	for _, p := range config.AllProducts {
		c.groups[p] = buildChannel(p, accounts, c.statuses, now)
		c.individual[p] = map[string]config.ChannelModels{}
	}
	for _, a := range accounts {
		expire(a.CooldownUntil)
		expire(a.TokenExpiresAt)
		for _, t := range a.ModelCooldowns {
			expire(t)
		}
		for _, st := range c.statuses[a.ID] {
			expire(st.CheckedAt + probeTTL.Milliseconds())
		}
		if byID := c.individual[a.Product]; byID != nil {
			byID[a.ID] = buildChannel(a.Product, []config.Account{a}, c.statuses, now)
		}
	}
	r.catalog = c
	return c
}
func (r *Router) ChannelCatalogs() (map[string]config.ChannelModels, map[string]map[string]config.ModelStatus) {
	c := r.snapshot()
	return c.groups, c.statuses
}
func buildChannel(product string, accounts []config.Account, statuses map[string]map[string]config.ModelStatus, now int64) config.ChannelModels {
	out := config.ChannelModels{Product: product, Chat: []config.ModelView{}, Media: []config.ModelView{}, Unavailable: []config.ModelView{}}
	other := map[string]bool{}
	best := map[string]config.ModelView{}
	var order []string
	for _, acc := range accounts {
		if !acc.Enabled {
			continue
		}
		for _, m := range acc.Models {
			if acc.Product != product {
				other[m.ID] = true
				continue
			}
			status, label := availability(acc, m, statuses[acc.ID][m.ID], now)
			if prev, ok := best[m.ID]; ok {
				if statusRank(prev.Status) >= statusRank(status) {
					continue
				}
			} else {
				order = append(order, m.ID)
			}
			best[m.ID] = config.ModelView{ModelInfo: m, Status: status, StatusText: label}
		}
	}
	for _, id := range order {
		view := best[id]
		view.AlsoOnOther = other[id]
		switch {
		case IsMediaModel(view.ModelInfo) && view.Status != "unavailable":
			out.Media = append(out.Media, view)
		case IsExcludedForProduct(product, view.ModelInfo):
			out.StaticExcluded++
		case view.Status == "unavailable":
			out.Unavailable = append(out.Unavailable, view)
		default:
			out.Chat = append(out.Chat, view)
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

func (r *Router) AccountCatalogs(product string) map[string]config.ChannelModels {
	if !config.IsKnownProduct(product) {
		return map[string]config.ChannelModels{}
	}
	return r.snapshot().individual[config.NormalizeProduct(product)]
}
