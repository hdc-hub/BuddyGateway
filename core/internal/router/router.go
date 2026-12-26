package router

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"buddy-gateway/internal/auth"
	"buddy-gateway/internal/config"
	"buddy-gateway/internal/upstream"
)

// MergedModel represents a single model entry in the unified /v1/models and Routing UI.
type MergedModel struct {
	ID                string            `json:"id"`
	Name              string            `json:"name"`
	SelectedProduct   string            `json:"selectedProduct"`
	AvailableProducts []string          `json:"availableProducts"`
	HasConflict       bool              `json:"hasConflict"`
	Override          string            `json:"override,omitempty"`
	CreditsByProduct  map[string]string `json:"creditsByProduct"`
	MaxInputTokens    int               `json:"maxInputTokens,omitempty"`
	MaxOutputTokens   int               `json:"maxOutputTokens,omitempty"`
	SupportsImages    bool              `json:"supportsImages"`
	SupportsTools     bool              `json:"supportsTools"`
	SupportsReasoning bool              `json:"supportsReasoning"`
	Category          string            `json:"category"`
	Description       string            `json:"description,omitempty"`
}

type RouteSelection struct {
	Account       config.Account
	UpstreamModel string
	Product       string
}

type Router struct {
	Store    *config.Store
	Auth     *auth.Client
	Upstream *upstream.Client

	rrMu sync.Mutex
	rr   map[string]int

	refreshMu    sync.Mutex
	accountLocks map[string]*sync.Mutex
}

func New(store *config.Store, authClient *auth.Client, up *upstream.Client) *Router {
	return &Router{
		Store:        store,
		Auth:         authClient,
		Upstream:     up,
		rr:           map[string]int{},
		accountLocks: map[string]*sync.Mutex{},
	}
}

// StartBackgroundLoop periodically refreshes expiring tokens and stale model/credit snapshots.
func (r *Router) StartBackgroundLoop(ctx context.Context) {
	// Initial quick sync on boot (non-blocking).
	go r.SyncAll(ctx, false)

	ticker := time.NewTicker(2 * time.Minute)
	go func() {
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				r.SyncAll(ctx, false)
			}
		}
	}()
}

func (r *Router) SyncAll(ctx context.Context, force bool) {
	accounts := r.Store.Accounts()
	var wg sync.WaitGroup
	for _, acc := range accounts {
		if !acc.Enabled {
			continue
		}
		id := acc.ID
		wg.Add(1)
		go func() {
			defer wg.Done()
			cctx, cancel := context.WithTimeout(ctx, 45*time.Second)
			defer cancel()
			_, _ = r.SyncAccount(cctx, id, force)
		}()
	}
	wg.Wait()
}

// SyncAccount refreshes token (if expiring or forced), fetches model catalog, and updates credits.
func (r *Router) SyncAccount(ctx context.Context, accountID string, force bool) (config.Account, error) {
	acc, err := r.refreshAccountToken(ctx, accountID, force)
	if acc.ID == "" {
		return config.Account{}, err
	}
	var lastErr string
	if err != nil {
		lastErr = err.Error()
	}

	// Fetch models if forced, empty, or stale.
	catalogStale := len(acc.Models) == 0 || time.Since(time.UnixMilli(acc.ModelsUpdatedAt)) > config.DefaultCatalogTTL
	if force || catalogStale {
		models, src, err := r.Upstream.FetchModels(ctx, acc)
		if err == nil && len(models) > 0 {
			acc.Models = models
			acc.ModelsSource = src
			acc.ModelsUpdatedAt = time.Now().UnixMilli()
		} else if err != nil && lastErr == "" {
			lastErr = "models: " + err.Error()
		}
	}

	// Fetch credits if forced or stale (> 15m).
	creditsStale := acc.Credits.UpdatedAt == 0 || time.Since(time.UnixMilli(acc.Credits.UpdatedAt)) > 15*time.Minute
	if !force && !catalogStale && !creditsStale && err == nil && !isAuthErrorText(acc.Credits.LastError) {
		// An idle tick must not rewrite the file or erase a previous login error.
		return acc, nil
	}
	if force || creditsStale {
		acc.Credits = r.Upstream.FetchCredits(ctx, acc)
	}
	if isAuthErrorText(acc.Credits.LastError) && !force && strings.TrimSpace(acc.RefreshToken) != "" && lastErr == "" {
		if refreshed, rErr := r.ForceRefresh(ctx, acc.ID); rErr == nil && refreshed.BearerToken != "" {
			acc = refreshed
			acc.Credits = r.Upstream.FetchCredits(ctx, acc)
		} else if rErr != nil {
			lastErr = rErr.Error()
		}
	}
	if lastErr == "" && isAuthErrorText(acc.Credits.LastError) {
		lastErr = acc.Credits.LastError
	}

	acc.LastError = lastErr
	updated, _, err := r.Store.UpdateAccount(acc.ID, func(dst *config.Account) {
		dst.Models = acc.Models
		dst.ModelsSource = acc.ModelsSource
		dst.ModelsUpdatedAt = acc.ModelsUpdatedAt
		dst.Credits = acc.Credits
		dst.LastError = acc.LastError
	})
	if err != nil {
		return acc, err
	}
	if updated.Exhausted() {
		r.AdvanceQuota(updated)
	}
	return updated, nil
}

// ParseModelPrefix extracts optional explicit product prefix: "wb/<id>" or "cb/<id>".
func ParseModelPrefix(raw string) (forcedProduct, modelID string) {
	s := strings.TrimSpace(raw)
	lower := strings.ToLower(s)
	for _, p := range []struct {
		prefix  string
		product string
	}{
		{"wb/", config.ProductWorkBuddy},
		{"wb:", config.ProductWorkBuddy},
		{"workbuddy/", config.ProductWorkBuddy},
		{"cb/", config.ProductCodeBuddy},
		{"cb:", config.ProductCodeBuddy},
		{"codebuddy/", config.ProductCodeBuddy},
		{"qw/", config.ProductQwenWork},
		{"qw:", config.ProductQwenWork},
		{"qwenwork/", config.ProductQwenWork},
	} {
		if strings.HasPrefix(lower, p.prefix) {
			return p.product, strings.TrimSpace(s[len(p.prefix):])
		}
	}
	return "", s
}

// SelectAccount chooses the best active account for a requested model (chat/image/search).
func (r *Router) SelectAccount(ctx context.Context, requestedModel, preferredProduct string) (RouteSelection, error) {
	forcedProduct, cleanModel := ParseModelPrefix(requestedModel)
	if forcedProduct == "" && preferredProduct != "" {
		forcedProduct = config.NormalizeProduct(preferredProduct)
	}

	cfg := r.Store.Config()
	accounts := r.Store.Accounts()
	nowMs := time.Now().UnixMilli()

	// Filter enabled & non-cooled-down accounts.
	var enabled []config.Account
	for _, a := range accounts {
		if !a.Enabled || strings.TrimSpace(a.BearerToken) == "" {
			continue
		}
		if a.CooldownUntil > nowMs {
			continue
		}
		if cleanModel != "" && a.ModelCooldowns[cleanModel] > nowMs {
			continue
		}
		enabled = append(enabled, a)
	}
	if len(enabled) == 0 {
		// Fall back to enabled accounts ignoring cooldown if everything is cooling down.
		for _, a := range accounts {
			if a.Enabled && strings.TrimSpace(a.BearerToken) != "" {
				enabled = append(enabled, a)
			}
		}
	}
	if len(enabled) == 0 {
		return RouteSelection{}, fmt.Errorf("no active WorkBuddy or CodeBuddy accounts logged in")
	}

	// Determine target product / explicit account override.
	targetAccountID := ""
	targetProduct := forcedProduct

	if targetProduct == "" && cleanModel != "" {
		if ov, ok := cfg.RouteOverrides[cleanModel]; ok && ov != "" {
			switch ov {
			case config.ProductWorkBuddy, config.ProductCodeBuddy, config.ProductQwenWork:
				targetProduct = ov
			default:
				targetAccountID = ov
			}
		}
	}

	// 1. Direct account ID override.
	if targetAccountID != "" {
		for _, a := range enabled {
			if a.ID == targetAccountID {
				acc := r.ensureFreshToken(ctx, a)
				return RouteSelection{Account: acc, UpstreamModel: cleanModel, Product: acc.Product}, nil
			}
		}
	}

	// 2. If product is specified, pick among accounts of that product (preferring ones whose catalog lists cleanModel).
	if targetProduct != "" {
		var prodAll, prodExact []config.Account
		for _, a := range enabled {
			if a.Product != targetProduct {
				continue
			}
			prodAll = append(prodAll, a)
			if accountHasModel(a, cleanModel) {
				prodExact = append(prodExact, a)
			}
		}
		pool := prodExact
		if len(pool) == 0 {
			pool = prodAll
		}
		if len(pool) == 0 {
			return RouteSelection{}, fmt.Errorf("no active %s account available for model %q", targetProduct, requestedModel)
		}
		chosen := r.pickRR(targetProduct+":"+cleanModel, pool)
		chosen = r.ensureFreshToken(ctx, chosen)
		return RouteSelection{Account: chosen, UpstreamModel: cleanModel, Product: chosen.Product}, nil
	}

	// 3. Auto-route by model catalog: find all accounts that offer cleanModel.
	if cleanModel != "" {
		type candidate struct {
			acc  config.Account
			mult float64
		}
		var matches []candidate
		for _, a := range enabled {
			if m, ok := findAccountModel(a, cleanModel); ok {
				mult := math.Inf(1)
				if m.CreditMultiplier != nil {
					mult = *m.CreditMultiplier
				} else if m.Free {
					mult = 0
				}
				matches = append(matches, candidate{acc: a, mult: mult})
			}
		}
		if len(matches) > 0 {
			// Pick lowest credit multiplier (so e.g. free 0.00x wins over 0.11x).
			bestMult := matches[0].mult
			for _, m := range matches[1:] {
				if m.mult < bestMult {
					bestMult = m.mult
				}
			}
			var best []config.Account
			for _, m := range matches {
				if m.mult == bestMult || (math.IsInf(bestMult, 1) && math.IsInf(m.mult, 1)) {
					best = append(best, m.acc)
				}
			}
			chosen := r.pickRR("auto:"+cleanModel, best)
			chosen = r.ensureFreshToken(ctx, chosen)
			return RouteSelection{Account: chosen, UpstreamModel: cleanModel, Product: chosen.Product}, nil
		}
	}

	// 4. Fallback: pick any enabled account (prefer codebuddy for generic/search if no model specified).
	chosen := r.pickRR("fallback", enabled)
	chosen = r.ensureFreshToken(ctx, chosen)
	return RouteSelection{Account: chosen, UpstreamModel: cleanModel, Product: chosen.Product}, nil
}

// SelectChannelAccount strictly locks a request to one channel. The model must
// be a usable (non-excluded, non-media) chat model present on that channel's
// catalog; otherwise the request is rejected instead of crossing channels.
func (r *Router) SelectChannelAccount(ctx context.Context, product, modelID string, allowMedia bool) (RouteSelection, error) {
	product = config.NormalizeProduct(product)
	_, cleanModel := ParseModelPrefix(modelID)

	return r.selectEligible(ctx, product, cleanModel, allowMedia, "")
}

// AlternateAccount excludes the failed account and never crosses a channel.
func (r *Router) AlternateAccount(ctx context.Context, failed config.Account, model string) (RouteSelection, error) {
	return r.selectEligible(ctx, failed.Product, model, false, failed.ID)
}

func (r *Router) selectEligible(ctx context.Context, product, cleanModel string, allowMedia bool, skipID string) (RouteSelection, error) {
	now := time.Now().UnixMilli()
	var pool []config.Account
	active, known := false, false
	accounts := r.Store.Accounts()
	policy := r.Store.Schedule(product)
	if policy.Mode == config.Sequential {
		for _, a := range accounts {
			if a.ID == policy.Current && a.Exhausted() {
				r.AdvanceQuota(a)
				policy = r.Store.Schedule(product)
				break
			}
		}
	}
	for _, a := range accounts {
		if !a.Enabled || a.Product != product || a.ID == skipID || strings.TrimSpace(a.BearerToken) == "" {
			continue
		}
		active = true

		if cleanModel != "" {
			m, ok := findAccountModel(a, cleanModel)
			if !ok || IsExcludedForProduct(product, m) || (IsMediaModel(m) && !allowMedia) {
				continue
			}
			known = true
			status, _ := availability(a, m, r.Store.ModelStatusFor(a.ID, m.ID), now)
			if status == "unavailable" || a.ModelCooldowns[cleanModel] > now {
				continue
			}
		} else if a.Exhausted() || !a.ReadyForDispatch(now) {
			continue
		}
		pool = append(pool, a)
	}
	if len(pool) == 0 {
		if active && cleanModel != "" && !known {
			return RouteSelection{}, fmt.Errorf("model %q is not available on the %s channel", cleanModel, product)
		}
		return RouteSelection{}, fmt.Errorf("no active %s account ready for model %q", product, cleanModel)
	}
	// An alternate is selected from a smaller pool. Advancing the normal
	// cursor here would skip the next account on healthy requests.
	key := "channel:" + product + ":" + strings.ToLower(cleanModel)
	if skipID != "" {
		key = "alternate:" + key
	}
	// A manual preference survives drag ordering. Sequential mode starts at
	// the saved cursor and wraps around only when necessary.
	priority := func(id string) int {
		pos := slices.Index(policy.Order, id)
		if pos < 0 {
			return len(policy.Order)
		}
		switch policy.Mode {
		case config.Sequential:
			return (pos + len(policy.Order) - slices.Index(policy.Order, policy.Current)) % len(policy.Order)
		case config.Manual:
			if id == policy.Primary {
				return -1
			}
		}
		return pos
	}
	sort.SliceStable(pool, func(i, j int) bool { return priority(pool[i].ID) < priority(pool[j].ID) })
	chosen := pool[0]
	if policy.Mode == config.Balanced {
		chosen = r.pickRR(key, pool)
	}
	chosen = r.ensureFreshToken(ctx, chosen)
	return RouteSelection{Account: chosen, UpstreamModel: cleanModel, Product: product}, nil
}

func (r *Router) AdvanceQuota(a config.Account) {
	if err := r.Store.Advance(a.Product, a.ID); err != nil {
		log.Printf("save scheduling cursor: %v", err)
	}
}

// DefaultEffort returns the model's catalog-declared default reasoning effort
// (or a sensible supported value) so requests without an explicit effort do not
// fail upstream with 11150.
func (r *Router) DefaultEffort(accountID, modelID string) string {
	acc, ok := r.Store.GetAccount(accountID)
	if !ok {
		return ""
	}
	for _, m := range acc.Models {
		if !strings.EqualFold(m.ID, modelID) && !strings.EqualFold(m.UpstreamID, modelID) {
			continue
		}
		if m.Reasoning == nil {
			return ""
		}
		// Catalog entries use either "defaultEffort" (newer shape) or a plain
		// "effort" (older shape). Both describe the effort the model expects when
		// the client does not send one; thinking-only models reject requests
		// without it (upstream 11150).
		if e, ok := m.Reasoning["defaultEffort"].(string); ok && strings.TrimSpace(e) != "" {
			return e
		}
		if e, ok := m.Reasoning["effort"].(string); ok && strings.TrimSpace(e) != "" {
			return e
		}
		if arr, ok := m.Reasoning["supportedEfforts"].([]any); ok {
			for _, want := range []string{"high", "medium", "low"} {
				for _, v := range arr {
					if s, ok := v.(string); ok && strings.EqualFold(s, want) {
						return s
					}
				}
			}
			for _, v := range arr {
				if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
					return s
				}
			}
		}
	}
	return ""
}

// SelectForAccount picks a specific account ID (used by UI "Test model" button).
func (r *Router) SelectForAccount(ctx context.Context, accountID string) (config.Account, error) {
	acc, ok := r.Store.GetAccount(accountID)
	if !ok {
		return config.Account{}, fmt.Errorf("account not found: %s", accountID)
	}
	if !acc.Enabled {
		return config.Account{}, fmt.Errorf("账号已停用")
	}
	return r.ensureFreshToken(ctx, acc), nil
}

// MarkCooldown records a temporary cooldown after upstream 429/rate-limit.
func (r *Router) MarkCooldown(accountID, model string, d time.Duration) {
	if d <= 0 {
		d = 2 * time.Minute
	}
	until := time.Now().Add(d).UnixMilli()
	_, _, _ = r.Store.UpdateAccount(accountID, func(a *config.Account) {
		if model != "" {
			if a.ModelCooldowns == nil {
				a.ModelCooldowns = map[string]int64{}
			}
			if m, ok := findAccountModel(*a, model); ok {
				model = m.ID
			}
			a.ModelCooldowns[model] = until
		} else {
			a.CooldownUntil = until
		}
	})
}

// MergedModels builds the unified model catalog across all enabled accounts,
// tagging duplicate models and computing the active route for each.
func (r *Router) MergedModels(filterProduct string) []MergedModel {
	cfg := r.Store.Config()
	accounts := r.Store.Accounts()

	type entry struct {
		byProduct map[string]config.ModelInfo
		products  []string
	}
	byID := map[string]*entry{}
	var order []string

	for _, acc := range accounts {
		if !acc.Enabled {
			continue
		}
		if filterProduct != "" && acc.Product != config.NormalizeProduct(filterProduct) {
			continue
		}
		for _, m := range acc.Models {
			e, exists := byID[m.ID]
			if !exists {
				e = &entry{byProduct: map[string]config.ModelInfo{}}
				byID[m.ID] = e
				order = append(order, m.ID)
			}
			if _, hasProd := e.byProduct[acc.Product]; !hasProd {
				e.byProduct[acc.Product] = m
				e.products = append(e.products, acc.Product)
			}
		}
	}

	out := make([]MergedModel, 0, len(order))
	for _, id := range order {
		e := byID[id]
		sort.Strings(e.products)

		// Determine default selected product (lowest credit multiplier wins; tie -> codebuddy then workbuddy).
		selected := e.products[0]
		bestMult := math.Inf(1)
		for _, prod := range e.products {
			mi := e.byProduct[prod]
			mult := math.Inf(1)
			if mi.CreditMultiplier != nil {
				mult = *mi.CreditMultiplier
			} else if mi.Free {
				mult = 0
			}
			if mult < bestMult {
				bestMult = mult
				selected = prod
			}
		}

		override := cfg.RouteOverrides[id]
		if override == config.ProductWorkBuddy || override == config.ProductCodeBuddy || override == config.ProductQwenWork {
			if _, ok := e.byProduct[override]; ok {
				selected = override
			}
		}

		primary := e.byProduct[selected]
		creditsMap := make(map[string]string, len(e.products))
		for _, prod := range e.products {
			c := e.byProduct[prod].Credits
			if c == "" {
				if e.byProduct[prod].Free {
					c = "x0.00"
				} else {
					c = "-"
				}
			}
			creditsMap[prod] = c
		}

		out = append(out, MergedModel{
			ID:                id,
			Name:              primary.Name,
			SelectedProduct:   selected,
			AvailableProducts: e.products,
			HasConflict:       len(e.products) > 1,
			Override:          override,
			CreditsByProduct:  creditsMap,
			MaxInputTokens:    primary.MaxInputTokens,
			MaxOutputTokens:   primary.MaxOutputTokens,
			SupportsImages:    primary.SupportsImages,
			SupportsTools:     primary.SupportsTools,
			SupportsReasoning: primary.SupportsReasoning,
			Category:          primary.Category,
			Description:       primary.Description,
		})
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].HasConflict != out[j].HasConflict {
			return out[i].HasConflict
		}
		if out[i].Category != out[j].Category {
			return out[i].Category < out[j].Category
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func (r *Router) lockAccountRefresh(accountID string) func() {
	r.refreshMu.Lock()
	if r.accountLocks == nil {
		r.accountLocks = map[string]*sync.Mutex{}
	}
	mu, ok := r.accountLocks[accountID]
	if !ok {
		mu = &sync.Mutex{}
		r.accountLocks[accountID] = mu
	}
	r.refreshMu.Unlock()

	mu.Lock()
	return mu.Unlock
}

func (r *Router) refreshAccountToken(ctx context.Context, accountID string, force bool) (config.Account, error) {
	unlock := r.lockAccountRefresh(accountID)
	defer unlock()

	acc, ok := r.Store.GetAccount(accountID)
	if !ok {
		return config.Account{}, fmt.Errorf("account not found: %s", accountID)
	}
	needs := auth.ShouldRefresh(acc, config.DefaultRefreshWindow, time.Now()) ||
		(force && strings.TrimSpace(acc.RefreshToken) != "")
	if !needs {
		return acc, nil
	}

	// Decouple from caller cancellation so an in-flight refresh-token rotation
	// cannot be aborted mid-response and lose the newly issued refresh token.
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	defer cancel()
	tok, err := r.Auth.Refresh(rctx, acc)
	if err != nil {
		return acc, err
	}

	updated, ok, saveErr := r.Store.UpdateAccount(acc.ID, func(a *config.Account) {
		a.BearerToken = tok.BearerToken
		if tok.RefreshToken != "" {
			a.RefreshToken = tok.RefreshToken
		}
		if tok.ExpiresIn > 0 {
			a.TokenExpiresAt = time.Now().UnixMilli() + tok.ExpiresIn*1000
		}
		if tok.Domain != "" {
			a.Domain = tok.Domain
		}
		a.LastError = ""
	})
	if saveErr != nil {
		return acc, saveErr
	}
	if ok {
		return updated, nil
	}
	return acc, nil
}

// ForceRefresh attempts an immediate token refresh for accountID and records
// any failure in LastError so the UI can surface re-login prompts.
func (r *Router) ForceRefresh(ctx context.Context, accountID string) (config.Account, error) {
	acc, err := r.refreshAccountToken(ctx, accountID, true)
	if err != nil && accountID != "" {
		r.MarkAuthError(accountID, err.Error())
	}
	return acc, err
}

// MarkAuthError records an authentication failure on an account.
func (r *Router) MarkAuthError(accountID, errMsg string) {
	if strings.TrimSpace(accountID) == "" || strings.TrimSpace(errMsg) == "" {
		return
	}
	_, _, _ = r.Store.UpdateAccount(accountID, func(a *config.Account) {
		a.LastError = errMsg
	})
}

// ChatWithAuthRetry executes a chat request and, if upstream rejects with HTTP 401
// before any stream output, tries a single forced token refresh and retry.
// If refresh or retry still fails with 401, LastError is persisted on the account.
func (r *Router) ChatWithAuthRetry(ctx context.Context, req upstream.ChatRequest, onEvent func(upstream.StreamEvent)) (upstream.ChatResult, error) {
	res, err := r.Upstream.Chat(ctx, req, onEvent)
	if err == nil {
		return res, nil
	}
	var ue *upstream.UpstreamError
	if ctx.Err() != nil || res.Started || !errors.As(err, &ue) || ue.Status != http.StatusUnauthorized {
		return res, err
	}
	if strings.TrimSpace(req.Account.RefreshToken) == "" {
		r.MarkAuthError(req.Account.ID, err.Error())
		return res, err
	}
	refreshed, rErr := r.ForceRefresh(ctx, req.Account.ID)
	if rErr != nil || refreshed.BearerToken == "" || refreshed.BearerToken == req.Account.BearerToken {
		if rErr == nil {
			r.MarkAuthError(req.Account.ID, err.Error())
		}
		return res, err
	}
	retryReq := req
	retryReq.Account = refreshed
	res2, err2 := r.Upstream.Chat(ctx, retryReq, onEvent)
	if err2 != nil {
		var ue2 *upstream.UpstreamError
		if errors.As(err2, &ue2) && ue2.Status == http.StatusUnauthorized {
			r.MarkAuthError(req.Account.ID, err2.Error())
		}
	}
	return res2, err2
}

func isAuthErrorText(msg string) bool {
	s := strings.ToLower(strings.TrimSpace(msg))
	if s == "" {
		return false
	}
	return strings.Contains(s, "http 401") ||
		strings.Contains(s, "(401)") ||
		strings.Contains(s, "invalid_token") ||
		strings.Contains(s, "revoked") ||
		strings.Contains(s, "authorization required")
}

func (r *Router) ensureFreshToken(ctx context.Context, acc config.Account) config.Account {
	if !auth.ShouldRefresh(acc, config.DefaultRefreshWindow, time.Now()) {
		return acc
	}
	updated, err := r.refreshAccountToken(ctx, acc.ID, false)
	if err != nil {
		return acc
	}
	return updated
}

func (r *Router) pickRR(key string, pool []config.Account) config.Account {
	if len(pool) == 1 {
		return pool[0]
	}
	r.rrMu.Lock()
	defer r.rrMu.Unlock()
	idx := r.rr[key] % len(pool)
	r.rr[key] = idx + 1
	return pool[idx]
}

func accountHasModel(a config.Account, modelID string) bool {
	_, ok := findAccountModel(a, modelID)
	return ok
}

func findAccountModel(a config.Account, modelID string) (config.ModelInfo, bool) {
	// An upstream alias may also be another catalog entry's public ID.
	var alias *config.ModelInfo
	for i := range a.Models {
		m := &a.Models[i]
		if strings.EqualFold(m.ID, modelID) {
			return *m, true
		}
		if alias == nil && strings.EqualFold(m.UpstreamID, modelID) {
			alias = m
		}
	}
	if alias != nil {
		return *alias, true
	}
	return config.ModelInfo{}, false
}
