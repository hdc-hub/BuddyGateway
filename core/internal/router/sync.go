package router

import (
	"buddy-gateway/internal/config"
	"context"
	"fmt"
	"strings"
	"time"
)

type syncFlight struct {
	done    chan struct{}
	force   bool
	account config.Account
	err     error
}

// Share one sync per account. A pending forced refresh must not be lost to an idle tick.
func (r *Router) SyncAccount(ctx context.Context, id string, force bool) (config.Account, error) {
	for {
		if err := ctx.Err(); err != nil {
			return config.Account{}, err
		}
		r.flightsMu.Lock()
		if r.flights == nil {
			r.flights = map[string]*syncFlight{}
		}
		if f := r.flights[id]; f != nil {
			r.flightsMu.Unlock()
			select {
			case <-ctx.Done():
				return config.Account{}, ctx.Err()
			case <-f.done:
			}
			if force && !f.force {
				continue
			}
			return f.account, f.err
		}
		f := &syncFlight{done: make(chan struct{}), force: force}
		r.flights[id] = f
		r.flightsMu.Unlock()
		f.account, f.err = r.syncOne(ctx, id, force)
		r.flightsMu.Lock()
		delete(r.flights, id)
		close(f.done)
		r.flightsMu.Unlock()
		return f.account, f.err
	}
}

func applyCatalog(a *config.Account, models []config.ModelInfo, src string, err error) {
	if err != nil || len(models) == 0 || strings.HasSuffix(src, "_tiers") {
		a.CatalogWarning = "目录更新失败"
		if len(a.Models) > 0 {
			return
		}
		if len(models) == 0 || err != nil {
			return
		}
		a.Models, a.ModelsSource = models, src
		a.ModelsUpdatedAt = 0
		return
	}
	a.Models, a.ModelsSource = models, src
	a.ModelsUpdatedAt = time.Now().UnixMilli()
	a.CatalogWarning = ""
}

func mergeCredits(last, next config.CreditsSnapshot) config.CreditsSnapshot {
	if next.LastError == "" && (next.Remaining != nil || next.Unlimited) {
		return next
	}
	last.LastError = next.LastError
	if last.LastError == "" {
		last.LastError = "未返回有效余额"
	}
	return last
}

func (r *Router) syncOne(ctx context.Context, id string, force bool) (config.Account, error) {
	a, refreshErr := r.refreshAccountToken(ctx, id, force)
	if a.ID == "" {
		return a, refreshErr
	}
	catalog := force || len(a.Models) == 0 || a.CatalogWarning != "" || strings.HasSuffix(a.ModelsSource, "_tiers") || time.Since(time.UnixMilli(a.ModelsUpdatedAt)) > config.DefaultCatalogTTL
	credits := force || a.Credits.LastError != "" || time.Since(time.UnixMilli(a.Credits.UpdatedAt)) > 15*time.Minute
	if !catalog && !credits && refreshErr == nil {
		return a, nil
	}
	if catalog {
		m, src, err := r.Upstream.FetchModels(ctx, a)
		applyCatalog(&a, m, src, err)
	}
	if credits {
		c := r.Upstream.FetchCredits(ctx, a)
		if isAuthErrorText(c.LastError) && !force && a.RefreshToken != "" && refreshErr == nil && ctx.Err() == nil {
			fresh, err := r.ForceRefresh(ctx, id)
			if err != nil {
				refreshErr = err
			} else if fresh.LoginGeneration == a.LoginGeneration {
				a.BearerToken = fresh.BearerToken
				c = r.Upstream.FetchCredits(ctx, fresh)
			}
		}
		a.Credits = mergeCredits(a.Credits, c)
	}
	changed := false
	updated, found, err := r.Store.UpdateAccount(id, func(dst *config.Account) {
		if dst.LoginGeneration != a.LoginGeneration || dst.BearerToken != a.BearerToken {
			changed = true
			return
		}
		if catalog {
			dst.Models = a.Models
			dst.ModelsUpdatedAt = a.ModelsUpdatedAt
			dst.ModelsSource = a.ModelsSource
			dst.CatalogWarning = a.CatalogWarning
		}
		if credits {
			dst.Credits = a.Credits
		}
		if refreshErr != nil {
			dst.LastError = refreshErr.Error()
		} else if isAuthErrorText(a.Credits.LastError) {
			dst.LastError = a.Credits.LastError
		} else if credits && a.Credits.LastError == "" && dst.LastError == a.LastError {
			dst.LastError = ""
		}
	})
	if err != nil {
		return a, err
	}
	if !found || changed {
		return updated, fmt.Errorf("account changed during refresh")
	}
	if updated.Exhausted() {
		r.AdvanceQuota(updated)
	}
	return updated, nil
}
