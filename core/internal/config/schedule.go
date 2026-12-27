package config

import (
	"errors"
	"slices"
	"strings"
	"time"
)

const (
	Sequential = "sequential"
	Balanced   = "balanced"
	Manual     = "manual"
)

// Current is the sequential cursor. Temporary model failures never move it.
type Schedule struct {
	Mode    string   `json:"mode"`
	Order   []string `json:"order"`
	Primary string   `json:"primary"`
	Current string   `json:"current"`
}

func cloneSchedules(src map[string]Schedule) map[string]Schedule {
	dst := make(map[string]Schedule, len(src))
	for k, v := range src {
		v.Order = slices.Clone(v.Order)
		dst[k] = v
	}
	return dst
}

func (p Schedule) Resolve(product string, accounts []Account) Schedule {
	if p.Mode == "" {
		p.Mode = Sequential
	}
	ids := make([]string, 0)
	for _, a := range accounts {
		if a.Product == product {
			ids = append(ids, a.ID)
		}
	}
	order := make([]string, 0, len(ids))
	for _, id := range p.Order {
		if slices.Contains(ids, id) && !slices.Contains(order, id) {
			order = append(order, id)
		}
	}
	for _, id := range ids {
		if !slices.Contains(order, id) {
			order = append(order, id)
		}
	}
	p.Order = order
	first := ""
	if len(order) > 0 {
		first = order[0]
	}
	if !slices.Contains(order, p.Primary) {
		p.Primary = first
	}
	if !slices.Contains(order, p.Current) {
		p.Current = first
	}
	return p
}

func (s *Store) Schedule(product string) Schedule {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg.Schedules[product].Resolve(product, s.accounts)
}

func (s *Store) SaveSchedule(product string, p Schedule) (Schedule, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !slices.Contains(AllProducts, product) || !slices.Contains([]string{Sequential, Balanced, Manual}, p.Mode) {
		return Schedule{}, errors.New("invalid scheduling policy")
	}
	p.Current = ""
	clean := p.Resolve(product, s.accounts)
	if !slices.Equal(clean.Order, p.Order) || (p.Primary != "" && p.Primary != clean.Primary) {
		return Schedule{}, errors.New("account list changed; refresh before saving")
	}
	return clean, s.writeSchedule(product, clean)
}

func (s *Store) writeSchedule(product string, p Schedule) error {
	next := s.cfg
	next.Schedules = cloneSchedules(next.Schedules)
	p.Order = slices.Clone(p.Order)
	next.Schedules[product] = p
	if err := atomicWriteJSON(s.configPath, next); err != nil {
		return err
	}
	s.cfg = next
	return nil
}

// Advance only if a concurrent request or a user action hasn't moved the cursor.
func (s *Store) Advance(product, exhausted string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.cfg.Schedules[product].Resolve(product, s.accounts)
	if p.Mode != Sequential || p.Current != exhausted || len(p.Order) < 2 {
		return nil
	}
	i := slices.Index(p.Order, p.Current)
	for n := 1; n < len(p.Order); n++ {
		id := p.Order[(i+n)%len(p.Order)]
		for _, a := range s.accounts {
			if a.ID == id && a.Enabled && a.ReadyForDispatch(time.Now().UnixMilli()) && !a.Exhausted() {
				p.Current = id
				return s.writeSchedule(product, p)
			}
		}
	}
	return nil
}
func (a Account) Exhausted() bool {
	c := a.Credits
	return !c.Unlimited && c.Remaining != nil && *c.Remaining <= 0
}

func (a Account) NeedsLogin() bool {
	msg := strings.ToLower(a.LastError + " " + a.Credits.LastError)
	for _, part := range []string{"http 401", "(401)", "invalid_token", "invalid_grant", "revoked", "authorization required", "session not active", "refresh token", "token refresh failed"} {
		if strings.Contains(msg, part) {
			return true
		}
	}
	return false
}
func (a Account) ReadyForDispatch(now int64) bool {
	h := a.Health(now)
	return h == "ready" || h == "stale" || h == "exhausted"
}

func (s *Store) CatalogRevision() uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.revision
}
func (a Account) Health(now int64) string {
	switch {
	case !a.Enabled:
		return "disabled"
	case a.NeedsLogin() || strings.TrimSpace(a.BearerToken) == "" || (a.TokenExpiresAt > 0 && a.TokenExpiresAt <= now && a.RefreshToken == ""):
		return "login"
	case a.CooldownUntil > now:
		return "cooldown"
	case a.Exhausted():
		return "exhausted"
	case a.Credits.LastError != "" || a.CatalogWarning != "" || a.LastError != "":
		return "stale"
	default:
		return "ready"
	}
}
func SupportsSearch(product string) bool {
	return IsKnownProduct(product) && (NormalizeProduct(product) == ProductWorkBuddy || NormalizeProduct(product) == ProductCodeBuddy)
}
