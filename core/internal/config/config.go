package config

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"time"
)

const (
	DefaultHost                = "127.0.0.1"
	DefaultPort                = 8787
	DefaultIDEVersion          = "2.117.2"
	DefaultWorkBuddyIDEVersion = "1.119.0"
	DefaultWorkBuddyProductVer = "4.9.29177644"
	DefaultRefreshWindow       = 10 * time.Minute
	DefaultCatalogTTL          = 6 * time.Hour
	MaxLogEntries              = 200

	ProductWorkBuddy = "workbuddy"
	ProductCodeBuddy = "codebuddy"
	// ProductQwenWork is Alibaba QwenWork (千问办公), the domestic site
	// (qwenwork.cn). It uses a completely different upstream: Cosy signed
	// requests, double-wrapped SSE and a device authorization flow instead of
	// browser OAuth.
	ProductQwenWork     = "qwenwork"
	QwenMaxOutputTokens = 32000
	// ProductQwenWorkIntl is the international QwenWork site (qwenwork.ai).
	// It shares the QwenWork protocol family but has its own gateway, OAuth
	// client identity, refresh parameters and tier catalog.
	ProductQwenWorkIntl = "qwenwork-intl"

	SiteDomestic = "domestic"
	SiteGlobal   = "global"
)

// AllProducts lists every channel the gateway can serve, in display order.
var AllProducts = []string{ProductWorkBuddy, ProductCodeBuddy, ProductQwenWork, ProductQwenWorkIntl}

func NormalizeProduct(p string) string {
	switch strings.ToLower(strings.TrimSpace(p)) {
	case "workbuddy", "wb":
		return ProductWorkBuddy
	case "qwenwork", "qw":
		return ProductQwenWork
	case "qwenwork-intl", "qwenwork_intl", "qwi", "qwenwork-ai":
		return ProductQwenWorkIntl
	default:
		return ProductCodeBuddy
	}
}

// IsKnownProduct reports whether p maps to a supported channel.
func IsKnownProduct(p string) bool {
	switch strings.ToLower(strings.TrimSpace(p)) {
	case "workbuddy", "wb", "codebuddy", "cb", "workbuddy-ai", "workbuddy_ai", "qwenwork", "qw",
		"qwenwork-intl", "qwenwork_intl", "qwi", "qwenwork-ai":
		return true
	default:
		return false
	}
}

// ProductLabel is the human readable channel name shown in the UI.
func ProductLabel(product string) string {
	switch NormalizeProduct(product) {
	case ProductWorkBuddy:
		return "WorkBuddy"
	case ProductQwenWork:
		return "QwenWork"
	case ProductQwenWorkIntl:
		return "QwenWork 国际"
	default:
		return "WorkBuddy AI"
	}
}

func NormalizeSite(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "domestic", "cn", "china":
		return SiteDomestic
	case "global", "intl", "international":
		return SiteGlobal
	default:
		return SiteGlobal
	}
}

func DefaultSiteForProduct(product string) string {
	switch NormalizeProduct(product) {
	case ProductWorkBuddy, ProductQwenWork:
		// WorkBuddy and QwenWork (domestic) are bound to the domestic service.
		return SiteDomestic
	default:
		// CodeBuddy (WorkBuddy AI) and QwenWork Intl use the international one.
		return SiteGlobal
	}
}

func RandomHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// DefaultDataDir is where config/accounts/socket live when the core is started
// without an explicit --data-dir. It is intentionally relative to the process
// working directory: the core has no knowledge of the source tree.
func DefaultDataDir() string {
	if v := strings.TrimSpace(os.Getenv("BUDDY_GATEWAY_DATA_DIR")); v != "" {
		return v
	}
	if wd, err := os.Getwd(); err == nil {
		return filepath.Join(wd, "BuddyGatewayData")
	}
	return "BuddyGatewayData"
}

// Config is persisted in <DataDir>/config.json (0600).
// Each channel owns an independent API key; the unified /v1 entry has been retired.
type Config struct {
	Schedules          map[string]Schedule `json:"schedules,omitempty"`
	Host               string              `json:"host"`
	Port               int                 `json:"port"`
	APIKey             string              `json:"apiKey,omitempty"` // legacy unified key (unused, kept for config compatibility)
	WorkBuddyAPIKey    string              `json:"workbuddyApiKey"`
	WorkBuddyAIAPIKey  string              `json:"workbuddyAiApiKey"`
	QwenWorkAPIKey     string              `json:"qwenworkApiKey,omitempty"`
	QwenWorkIntlAPIKey string              `json:"qwenworkIntlApiKey,omitempty"`
	RequireAPIKey      bool                `json:"requireApiKey"`
	Desensitize        bool                `json:"desensitize"`
	RouteOverrides     map[string]string   `json:"routeOverrides"` // kept for per-channel account overrides
	DefaultImageMode   string              `json:"defaultImageModel,omitempty"`
}

func NewChannelAPIKey(prefix string) string {
	return "sk-bg-" + prefix + "-" + RandomHex(12)
}

func DefaultConfig() Config {
	return Config{
		Host:               DefaultHost,
		Port:               DefaultPort,
		WorkBuddyAPIKey:    NewChannelAPIKey("wb"),
		WorkBuddyAIAPIKey:  NewChannelAPIKey("ai"),
		QwenWorkAPIKey:     NewChannelAPIKey("qw"),
		QwenWorkIntlAPIKey: NewChannelAPIKey("qwi"),
		RequireAPIKey:      true,
		Desensitize:        true,
		RouteOverrides:     map[string]string{},
	}
}

// KeyForProduct returns the API key that guards a given channel.
func (c Config) KeyForProduct(product string) string {
	switch NormalizeProduct(product) {
	case ProductWorkBuddy:
		return c.WorkBuddyAPIKey
	case ProductQwenWork:
		return c.QwenWorkAPIKey
	case ProductQwenWorkIntl:
		return c.QwenWorkIntlAPIKey
	default:
		return c.WorkBuddyAIAPIKey
	}
}

// ModelStatus is the persisted availability result of one model for one account.
type ModelStatus struct {
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"` // "ok" | "unsupported" | "quota" | "rate_limited" | "network" | "static_excluded"
	CheckedAt int64  `json:"checkedAt,omitempty"`
	Detail    string `json:"detail,omitempty"`
}

// ModelView wraps a catalog model with its availability probe state for the UI.
type ModelView struct {
	ModelInfo
	Status      string `json:"status"`      // "ok" | "unprobed" | "unavailable" | "transient"
	StatusText  string `json:"statusText"`  // human-readable reason
	AlsoOnOther bool   `json:"alsoOnOther"` // same ID exists on the other channel
}

// ChannelModels groups the filtered/probed models of one channel for the UI.
type ChannelModels struct {
	Product        string      `json:"product"`
	Chat           []ModelView `json:"chat"`
	Media          []ModelView `json:"media"`       // image + video, folded group
	Unavailable    []ModelView `json:"unavailable"` // probed-bad chat models, folded group
	ChatTotal      int         `json:"chatTotal"`
	MediaTotal     int         `json:"mediaTotal"`
	UnavailableN   int         `json:"unavailableCount"`
	StaticExcluded int         `json:"staticExcludedCount"`
}

// ModelInfo describes one model reported by upstream /console or /v3/config.
type ModelInfo struct {
	ID                string         `json:"id"`
	UpstreamID        string         `json:"upstreamId"`
	Name              string         `json:"name"`
	Product           string         `json:"product"`
	Site              string         `json:"site"`
	Credits           string         `json:"credits,omitempty"`
	CreditMultiplier  *float64       `json:"creditMultiplier,omitempty"`
	Free              bool           `json:"free"`
	Description       string         `json:"description,omitempty"`
	MaxInputTokens    int            `json:"maxInputTokens,omitempty"`
	MaxOutputTokens   int            `json:"maxOutputTokens,omitempty"`
	SupportsImages    bool           `json:"supportsImages"`
	SupportsTools     bool           `json:"supportsTools"`
	SupportsReasoning bool           `json:"supportsReasoning"`
	OnlyReasoning     bool           `json:"onlyReasoning,omitempty"`
	Reasoning         map[string]any `json:"reasoning,omitempty"`
	Category          string         `json:"category,omitempty"` // "chat" | "image" | "video"
}

// CreditLot contains display data only. Never expose upstream IDs or raw attributes.
type CreditLot struct {
	Source    string  `json:"source"`
	Remaining float64 `json:"remaining"`
	ExpiresAt int64   `json:"expiresAt,omitempty"`
	CycleEnd  int64   `json:"cycleEnd,omitempty"`
}

// CreditsSnapshot stores the latest billing balance for display.
type CreditsSnapshot struct {
	Lots       []CreditLot `json:"lots,omitempty"`
	Incomplete bool        `json:"incomplete,omitempty"`
	Remaining  *float64    `json:"remaining,omitempty"`
	Total      *float64    `json:"total,omitempty"`
	Used       *float64    `json:"used,omitempty"`
	Unlimited  bool        `json:"unlimited,omitempty"`
	UpdatedAt  int64       `json:"updatedAt,omitempty"`
	LastError  string      `json:"lastError,omitempty"`
	PackageNum int         `json:"packageCount,omitempty"`
}

// Account represents one OAuth-authenticated WorkBuddy or CodeBuddy account.
type Account struct {
	CatalogWarning  string           `json:"catalogWarning,omitempty"`
	LoginGeneration uint64           `json:"loginGeneration,omitempty"`
	ID              string           `json:"id"`
	Label           string           `json:"label"`
	Product         string           `json:"product"` // "workbuddy" | "codebuddy"
	Site            string           `json:"site"`    // "domestic" | "global"
	Enabled         bool             `json:"enabled"`
	UserID          string           `json:"userId,omitempty"`
	UserName        string           `json:"userName,omitempty"`
	Email           string           `json:"email,omitempty"`
	EnterpriseID    string           `json:"enterpriseId,omitempty"`
	TenantID        string           `json:"tenantId,omitempty"`
	Domain          string           `json:"domain,omitempty"`
	BearerToken     string           `json:"bearerToken"`
	RefreshToken    string           `json:"refreshToken"`
	TokenExpiresAt  int64            `json:"tokenExpiresAt"` // unix ms
	CreatedAt       int64            `json:"createdAt"`      // unix ms
	UpdatedAt       int64            `json:"updatedAt"`      // unix ms
	LastError       string           `json:"lastError,omitempty"`
	CooldownUntil   int64            `json:"cooldownUntil,omitempty"`  // unix ms
	ModelCooldowns  map[string]int64 `json:"modelCooldowns,omitempty"` // modelID -> unix ms
	Credits         CreditsSnapshot  `json:"credits"`
	Models          []ModelInfo      `json:"models,omitempty"`
	ModelsUpdatedAt int64            `json:"modelsUpdatedAt,omitempty"`
	ModelsSource    string           `json:"modelsSource,omitempty"`
}

// PublicAccount is a sanitized view for Admin UI (strips secret tokens).
type PublicAccount struct {
	CatalogWarning  string          `json:"catalogWarning,omitempty"`
	Health          string          `json:"health"`
	ID              string          `json:"id"`
	Label           string          `json:"label"`
	Product         string          `json:"product"`
	Site            string          `json:"site"`
	Enabled         bool            `json:"enabled"`
	UserID          string          `json:"userId,omitempty"`
	UserName        string          `json:"userName,omitempty"`
	Email           string          `json:"email,omitempty"`
	EnterpriseID    string          `json:"enterpriseId,omitempty"`
	Domain          string          `json:"domain,omitempty"`
	HasRefreshToken bool            `json:"hasRefreshToken"`
	TokenExpiresAt  int64           `json:"tokenExpiresAt"`
	CreatedAt       int64           `json:"createdAt"`
	UpdatedAt       int64           `json:"updatedAt"`
	LastError       string          `json:"lastError,omitempty"`
	CooldownUntil   int64           `json:"cooldownUntil,omitempty"`
	Credits         CreditsSnapshot `json:"credits"`
	Models          []ModelInfo     `json:"models"`
	ModelsUpdatedAt int64           `json:"modelsUpdatedAt,omitempty"`
	ModelsSource    string          `json:"modelsSource,omitempty"`
}

func (a Account) Public() PublicAccount {
	models := a.Models
	if models == nil {
		models = []ModelInfo{}
	}
	return PublicAccount{
		ID:              a.ID,
		Label:           a.Label,
		Product:         a.Product,
		Site:            a.Site,
		Enabled:         a.Enabled,
		UserID:          a.UserID,
		UserName:        a.UserName,
		Email:           a.Email,
		EnterpriseID:    a.EnterpriseID,
		Domain:          a.Domain,
		HasRefreshToken: strings.TrimSpace(a.RefreshToken) != "",
		TokenExpiresAt:  a.TokenExpiresAt,
		CreatedAt:       a.CreatedAt,
		UpdatedAt:       a.UpdatedAt,
		LastError:       a.LastError,
		CooldownUntil:   a.CooldownUntil,
		Credits:         a.Credits,
		Models:          models,
		ModelsUpdatedAt: a.ModelsUpdatedAt,
		ModelsSource:    a.ModelsSource, CatalogWarning: a.CatalogWarning, Health: a.Health(time.Now().UnixMilli()),
	}
}

// Store manages thread-safe atomic persistence for config.json and accounts.json.
type Store struct {
	revision     uint64
	mu           sync.RWMutex
	dir          string
	configPath   string
	accountsPath string
	statusPath   string
	cfg          Config
	accounts     []Account
	modelStatus  map[string]map[string]ModelStatus // accountID -> modelID -> status
}

func NewStore(dataDir string) (*Store, error) {
	if strings.TrimSpace(dataDir) == "" {
		dataDir = DefaultDataDir()
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}
	s := &Store{
		dir:          dataDir,
		configPath:   filepath.Join(dataDir, "config.json"),
		accountsPath: filepath.Join(dataDir, "accounts.json"),
		statusPath:   filepath.Join(dataDir, "model-status.json"),
		modelStatus:  map[string]map[string]ModelStatus{},
	}
	if err := s.load(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) DataDir() string { return s.dir }

func (s *Store) SocketPath() string {
	return filepath.Join(s.dir, "admin.sock")
}

func (s *Store) load() error {
	// Load or initialize config.json
	if raw, err := os.ReadFile(s.configPath); err == nil {
		cfg := DefaultConfig()
		if err := json.Unmarshal(raw, &cfg); err != nil {
			return fmt.Errorf("parse %s: %w", s.configPath, err)
		}
		var rawKeys map[string]json.RawMessage
		_ = json.Unmarshal(raw, &rawKeys)
		_, hasIntlKey := rawKeys["qwenworkIntlApiKey"]
		upgraded := false
		for _, k := range []string{"workbuddyApiKey", "workbuddyAiApiKey", "qwenworkApiKey", "qwenworkIntlApiKey"} {
			if _, ok := rawKeys[k]; !ok {
				upgraded = true
			}
		}
		if cfg.Host == "" {
			cfg.Host = DefaultHost
			upgraded = true
		}
		if cfg.Port <= 0 || cfg.Port > 65535 {
			cfg.Port = DefaultPort
			upgraded = true
		}
		if strings.TrimSpace(cfg.WorkBuddyAPIKey) == "" {
			cfg.WorkBuddyAPIKey = NewChannelAPIKey("wb")
			upgraded = true
		}
		if strings.TrimSpace(cfg.WorkBuddyAIAPIKey) == "" {
			cfg.WorkBuddyAIAPIKey = NewChannelAPIKey("ai")
			upgraded = true
		}
		if strings.TrimSpace(cfg.QwenWorkAPIKey) == "" {
			cfg.QwenWorkAPIKey = NewChannelAPIKey("qw")
			upgraded = true
		}
		if !hasIntlKey || strings.TrimSpace(cfg.QwenWorkIntlAPIKey) == "" {
			cfg.QwenWorkIntlAPIKey = NewChannelAPIKey("qwi")
			upgraded = true
		}
		if cfg.RouteOverrides == nil {
			cfg.RouteOverrides = map[string]string{}
			upgraded = true
		}
		s.cfg = cfg
		if upgraded {
			// Persist missing keys/defaults after a schema upgrade.
			if err := atomicWriteJSON(s.configPath, s.cfg); err != nil {
				return fmt.Errorf("save upgraded configuration: %w", err)
			}
		}
	} else if os.IsNotExist(err) {
		s.cfg = DefaultConfig()
		if err := atomicWriteJSON(s.configPath, s.cfg); err != nil {
			return err
		}
	} else {
		return fmt.Errorf("read %s: %w", s.configPath, err)
	}

	// Load accounts.json
	if raw, err := os.ReadFile(s.accountsPath); err == nil {
		var list []Account
		if err := json.Unmarshal(raw, &list); err != nil {
			return fmt.Errorf("parse %s: %w", s.accountsPath, err)
		}
		for i := range list {
			list[i].Product = NormalizeProduct(list[i].Product)
			list[i].Site = NormalizeSite(list[i].Site)
			if list[i].Product == ProductQwenWork || list[i].Product == ProductQwenWorkIntl {
				for j, m := range list[i].Models {
					if m.MaxOutputTokens <= 0 || m.MaxOutputTokens > QwenMaxOutputTokens {
						list[i].Models[j].MaxOutputTokens = QwenMaxOutputTokens
					}
				}
				if strings.HasSuffix(list[i].ModelsSource, "_tiers") {
					list[i].CatalogWarning = "使用备用目录"
				}
			}
			if list[i].ModelCooldowns == nil {
				list[i].ModelCooldowns = map[string]int64{}
			}
		}
		s.accounts = list
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("read %s: %w", s.accountsPath, err)
	}
	if s.accounts == nil {
		s.accounts = []Account{}
	}

	// Load persisted model probe statuses.
	if raw, err := os.ReadFile(s.statusPath); err == nil {
		var st map[string]map[string]ModelStatus
		if err := json.Unmarshal(raw, &st); err != nil {
			return fmt.Errorf("parse %s: %w", s.statusPath, err)
		}
		s.modelStatus = st
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("read %s: %w", s.statusPath, err)
	}
	if s.modelStatus == nil {
		s.modelStatus = map[string]map[string]ModelStatus{}
	}
	return nil
}

// ModelStatuses returns a copy of all persisted probe results.
func (s *Store) ModelStatuses() map[string]map[string]ModelStatus {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[string]map[string]ModelStatus, len(s.modelStatus))
	for accID, m := range s.modelStatus {
		mm := make(map[string]ModelStatus, len(m))
		for k, v := range m {
			mm[k] = v
		}
		out[accID] = mm
	}
	return out
}

// ModelStatusFor avoids copying the entire probe history for a single route.
func (s *Store) ModelStatusFor(accountID, modelID string) ModelStatus {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.modelStatus[accountID][modelID]
}

// Publish probe snapshots only after successful persistence.
func (s *Store) editStatuses(update func(map[string]map[string]ModelStatus)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := maps.Clone(s.modelStatus)
	update(next)
	if err := atomicWriteJSON(s.statusPath, next); err != nil {
		return err
	}
	s.modelStatus = next
	s.revision++
	return nil
}

func (s *Store) SetModelStatus(accountID, modelID string, st ModelStatus) error {
	return s.SaveProbes(map[string]map[string]ModelStatus{accountID: {modelID: st}})
}
func (s *Store) SaveProbes(batch map[string]map[string]ModelStatus) error {
	return s.editStatuses(func(next map[string]map[string]ModelStatus) {
		for id, changes := range batch {
			m := maps.Clone(next[id])
			if m == nil {
				m = map[string]ModelStatus{}
			}
			maps.Copy(m, changes)
			next[id] = m
		}
	})
}
func (s *Store) ClearModelStatuses(id string) error {
	return s.editStatuses(func(next map[string]map[string]ModelStatus) {
		if id == "" {
			clear(next)
		} else {
			delete(next, id)
		}
	})
}
func (s *Store) ClearProductModelStatuses(product string) error {
	if !IsKnownProduct(product) {
		return fmt.Errorf("unknown product")
	}
	return s.editStatuses(func(next map[string]map[string]ModelStatus) {
		for _, a := range s.accounts {
			if a.Product == NormalizeProduct(product) {
				delete(next, a.ID)
			}
		}
	})
}

func (s *Store) Config() Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	cp := s.cfg
	cp.Schedules = cloneSchedules(s.cfg.Schedules)
	cp.RouteOverrides = make(map[string]string, len(s.cfg.RouteOverrides))
	for k, v := range s.cfg.RouteOverrides {
		cp.RouteOverrides[k] = v
	}
	return cp
}

func (s *Store) UpdateConfig(fn func(*Config)) (Config, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.cfg
	next.Schedules = cloneSchedules(s.cfg.Schedules)
	next.RouteOverrides = make(map[string]string, len(s.cfg.RouteOverrides))
	for k, v := range s.cfg.RouteOverrides {
		next.RouteOverrides[k] = v
	}
	fn(&next)
	if next.Host == "" {
		next.Host = DefaultHost
	}
	if next.Port <= 0 || next.Port > 65535 {
		next.Port = DefaultPort
	}
	if next.RouteOverrides == nil {
		next.RouteOverrides = map[string]string{}
	}
	if err := atomicWriteJSON(s.configPath, next); err != nil {
		return s.cfg, err
	}
	s.cfg = next
	return next, nil
}

func (s *Store) Accounts() []Account {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Account, len(s.accounts))
	for i, a := range s.accounts {
		out[i] = cloneAccount(a)
	}
	return out
}

func (s *Store) GetAccount(id string) (Account, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, a := range s.accounts {
		if a.ID == id {
			return cloneAccount(a), true
		}
	}
	return Account{}, false
}

func (s *Store) UpsertAccount(acc Account) (Account, error) {
	saved, _, err := s.SaveLogin(acc, false)
	return saved, err
}

// SaveLogin reports creation under the same lock as deduplication and the
// durable write. Never publish a new login if persistence failed.
func (s *Store) SaveLogin(acc Account, keepLabel bool) (saved Account, created bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	acc.Product = NormalizeProduct(acc.Product)
	acc.Site = NormalizeSite(acc.Site)
	now := time.Now().UnixMilli()
	if acc.ID == "" {
		acc.ID = acc.Product[:2] + "_" + RandomHex(6)
	}
	if acc.CreatedAt == 0 {
		acc.CreatedAt = now
	}
	acc.UpdatedAt = now
	if acc.ModelCooldowns == nil {
		acc.ModelCooldowns = map[string]int64{}
	}

	// Deduplicate by (product, site, userId) if userId is present.
	next := append([]Account(nil), s.accounts...)
	replaced := false
	for i := range s.accounts {
		if s.accounts[i].ID == acc.ID ||
			(acc.UserID != "" && s.accounts[i].Product == acc.Product && s.accounts[i].Site == acc.Site && s.accounts[i].UserID == acc.UserID) {
			acc.ID = s.accounts[i].ID
			acc.CreatedAt = s.accounts[i].CreatedAt
			old := s.accounts[i]
			acc.Enabled = old.Enabled
			acc.LoginGeneration = old.LoginGeneration + 1
			if acc.Credits.Remaining == nil && !acc.Credits.Unlimited {
				acc.Credits = old.Credits
				acc.Credits.LastError = ""
			}
			acc.ModelCooldowns = maps.Clone(old.ModelCooldowns)
			acc.CooldownUntil = old.CooldownUntil
			if len(acc.Models) == 0 && len(s.accounts[i].Models) > 0 {
				acc.Models = s.accounts[i].Models
				acc.ModelsUpdatedAt = s.accounts[i].ModelsUpdatedAt
				acc.ModelsSource = s.accounts[i].ModelsSource
				acc.CatalogWarning = old.CatalogWarning
			}
			if keepLabel && s.accounts[i].Label != "" {
				acc.Label = s.accounts[i].Label
			}
			next[i] = cloneAccount(acc)
			replaced = true
			break
		}
	}
	if !replaced {
		next = append(next, cloneAccount(acc))
	}
	if err := atomicWriteJSON(s.accountsPath, next); err != nil {
		return Account{}, false, err
	}
	s.accounts = next
	s.revision++
	return cloneAccount(acc), !replaced, nil
}

func (s *Store) UpdateAccount(id string, fn func(*Account)) (Account, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.accounts {
		if s.accounts[i].ID == id {
			next := cloneAccount(s.accounts[i])
			fn(&next)
			if reflect.DeepEqual(next, s.accounts[i]) {
				return cloneAccount(next), true, nil
			}
			next.UpdatedAt = time.Now().UnixMilli()
			previous := s.accounts[i]
			s.accounts[i] = next
			if err := atomicWriteJSON(s.accountsPath, s.accounts); err != nil {
				s.accounts[i] = previous
				return Account{}, true, err
			}
			s.revision++
			return cloneAccount(next), true, nil
		}
	}
	return Account{}, false, nil
}

func (s *Store) DeleteAccount(id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := -1
	for i := range s.accounts {
		if s.accounts[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return false, nil
	}
	next := append([]Account(nil), s.accounts[:idx]...)
	next = append(next, s.accounts[idx+1:]...)
	if next == nil {
		next = []Account{}
	}
	if err := atomicWriteJSON(s.accountsPath, next); err != nil {
		return false, err
	}
	s.accounts = next
	s.revision++
	return true, nil
}

func cloneAccount(a Account) Account {
	cp := a
	if a.Models != nil {
		cp.Models = make([]ModelInfo, len(a.Models))
		copy(cp.Models, a.Models)
	}
	cp.ModelCooldowns = make(map[string]int64, len(a.ModelCooldowns))
	for k, v := range a.ModelCooldowns {
		cp.ModelCooldowns[k] = v
	}
	return cp
}

func atomicWriteJSON(path string, v any) error {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp." + RandomHex(4)
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
