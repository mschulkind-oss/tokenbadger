package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
)

// DefaultPort is the fallback web server port if unspecified.
const DefaultPort = 8080

// DefaultHost is the fallback web server bind address.
const DefaultHost = "127.0.0.1"

// UserConfig defines user-level persistent settings stored in ~/.config/tokenbadger/config.json.
type UserConfig struct {
	Web        WebConfig        `json:"web"`
	OpenRouter OpenRouterConfig `json:"openrouter"`
	Quota      QuotaConfig      `json:"quota"`
	Collector  CollectorConfig  `json:"collector"`
	Pricing    PricingConfig    `json:"pricing"`
	Tags       TagsConfig       `json:"tags"`
}

// TagsConfig locates the append-only tag store. The jail's default durable
// dir is a read-only mount, so an operator points this at a writable dir
// instead of the server ever writing tags (design §5).

type TagsConfig struct {
	Path string `json:"path,omitempty"`
}

// PricingConfig is the subscription capacity R0 prices the shadow side
// from (price-model §5.1: fee / capacity_tokens). Capacity is configuration,
// never a Go literal: an unconfigured route prices to null with a named
// reason, never to a list-rate stand-in.
type PricingConfig struct {
	Subscriptions []pricing.Subscription     `json:"subscriptions,omitempty"`
	AccountPools  []pricing.AccountPoolAlias `json:"account_pools,omitempty"`
}

// Validate rejects a configuration that cannot price a subscription row.
// A bad entry is a load error naming the route, not a silent default.
func (c *UserConfig) Validate() error {
	for i := range c.Pricing.Subscriptions {
		s := &c.Pricing.Subscriptions[i]
		if s.Route == "" {
			return fmt.Errorf("pricing.subscriptions[%d]: route required", i)
		}
		if reason := s.Valid(); reason != "" {
			return fmt.Errorf("pricing.subscriptions[%d] (%s): %s", i, s.Route, reason)
		}
	}
	seenPools := make(map[string]struct{}, len(c.Pricing.AccountPools))
	seenCreds := make(map[string]string)
	for i, p := range c.Pricing.AccountPools {
		poolID := strings.TrimSpace(p.PoolID)
		if poolID == "" {
			return fmt.Errorf("pricing.account_pools[%d]: pool_id required", i)
		}
		if _, dup := seenPools[poolID]; dup {
			return fmt.Errorf("pricing.account_pools[%d] (%s): duplicate pool_id", i, poolID)
		}
		seenPools[poolID] = struct{}{}
		if len(p.Credentials) == 0 {
			return fmt.Errorf("pricing.account_pools[%d] (%s): at least one credential required", i, poolID)
		}
		for j, rawCred := range p.Credentials {
			cred := strings.TrimSpace(rawCred)
			if cred == "" {
				return fmt.Errorf("pricing.account_pools[%d] (%s): credentials[%d] must be non-empty", i, poolID, j)
			}
			if prevPool, exists := seenCreds[cred]; exists {
				return fmt.Errorf("pricing.account_pools[%d] (%s): credential %q already assigned to pool %q", i, poolID, cred, prevPool)
			}
			seenCreds[cred] = poolID
		}
	}
	return nil
}

// WebConfig configures the embedded dashboard server.
type WebConfig struct {
	Port           int    `json:"port"`
	Host           string `json:"host"`
	AutoRefreshSec int    `json:"auto_refresh_sec"`
}

// OpenRouterConfig configures upstream OpenRouter sync and reconciliation.
type OpenRouterConfig struct {
	AutoSync            bool   `json:"auto_sync"`
	SyncIntervalMinutes int    `json:"sync_interval_minutes"`
	ReconcileOnSync     bool   `json:"reconcile_on_sync"`
	SinceHours          int    `json:"since_hours,omitempty"`
	APIKey              string `json:"api_key,omitempty"`
	ManagementKey       string `json:"management_key,omitempty"`
}

// QuotaConfig configures prober intervals and database state.
type QuotaConfig struct {
	IntervalSec  int      `json:"interval_sec"`
	DbDir        string   `json:"db_dir,omitempty"`
	DurableDir   string   `json:"durable_dir,omitempty"` // legacy alias for DbDir
	SessionRoots []string `json:"session_roots"`         // workspace trees indexed by the session token cache
	// EdgeAttributionPath is the derived edge_id -> tokens/models JSON artifact
	// emitted by 'quota backfill' and read back by the edges API. When unset,
	// both default to <db_dir>/edge_attribution.json; a relative value resolves
	// against db_dir. The artifact is optional: a missing file means "no
	// reconstructed provenance", never an error.
	EdgeAttributionPath string `json:"edge_attribution_path,omitempty"`
}

// DefaultEdgeAttributionFile is the basename of the derived edge attribution
// artifact under the database directory. It is the read default for
// Quota.EdgeAttributionPath and the default 'quota backfill' write target, so
// the two cannot diverge.
const DefaultEdgeAttributionFile = "edge_attribution.json"

// ResolveEdgeAttributionPath returns the path for the derived edge attribution
// artifact. It is the single resolution shared by the 'quota backfill' writer
// and the edges API reader (see cmd/tokenbadger's resolveEdgeAttributionPath),
// so the artifact is always written and read at one path. Precedence: a
// non-empty cfg.Quota.EdgeAttributionPath (leading "~" expanded; a relative
// value resolved against dbDir), else <dbDir>/edge_attribution.json. The file
// is optional; callers treat a missing artifact as "no reconstructed
// provenance" rather than an error.
func ResolveEdgeAttributionPath(cfg *UserConfig, dbDir string) string {
	if cfg != nil {
		if p := strings.TrimSpace(cfg.Quota.EdgeAttributionPath); p != "" {
			p = ExpandHome(p)
			if filepath.IsAbs(p) {
				return p
			}
			return filepath.Join(dbDir, p)
		}
	}
	return filepath.Join(dbDir, DefaultEdgeAttributionFile)
}

// CollectorConfig configures the roots the usage collector enumerates.
type CollectorConfig struct {
	// SessionRoots are the parent directories the collector discovers agent
	// homes and repo session trees under. The name mirrors quota.session_roots
	// for parity, but the value set is the collector's own: see
	// DefaultCollectorRoots for why it cannot reuse the quota roots verbatim.
	SessionRoots []string `json:"session_roots"`
}

// DefaultUserConfig returns a fresh UserConfig with production defaults.
func DefaultUserConfig() *UserConfig {
	return &UserConfig{
		Web: WebConfig{
			Port:           DefaultPort,
			Host:           DefaultHost,
			AutoRefreshSec: 30,
		},
		OpenRouter: OpenRouterConfig{
			AutoSync:            true,
			SyncIntervalMinutes: 15,
			ReconcileOnSync:     true,
			SinceHours:          24,
		},
		Quota: QuotaConfig{
			IntervalSec:  30,
			SessionRoots: DefaultSessionRoots(),
		},
		Collector: CollectorConfig{
			SessionRoots: DefaultCollectorRoots(),
		},
	}
}

var configMu sync.RWMutex

// SessionRootsEnv overrides quota.session_roots with an OS path-list
// separated set of roots (colon on Unix). Unset or empty falls back to config.
const SessionRootsEnv = "TOKENBADGER_SESSION_ROOTS"

// DefaultSessionRoots returns the built-in session-scan roots. The list covers
// both deployment layouts: the host systemd service reads trees under $HOME,
// while the container jail mounts the same trees under /ctx plus /workspace.
// A leading "~" is expanded to $HOME by ResolveSessionRoots, and roots that do
// not exist on the current host are reported and skipped rather than treated
// as errors, so a single default is valid in both locations.
func DefaultSessionRoots() []string {
	return []string{
		"~/code",
		"~/projects",
		"~/.dotfiles",
		"~/.pi/agent/sessions",
		"/ctx/code",
		"/ctx/projects",
		"/ctx/.dotfiles",
		"/ctx/.pi/agent/sessions",
		"/workspace",
	}
}

// SessionRoot is one resolved session-scan root and whether it exists on disk.
type SessionRoot struct {
	Path   string
	Exists bool
}

// ResolveSessionRoots resolves the configured session-scan roots, in order,
// expanding a leading "~" to $HOME. Precedence is TOKENBADGER_SESSION_ROOTS,
// then cfg.Quota.SessionRoots, then DefaultSessionRoots. Nonexistent roots are
// kept with Exists=false so callers can report instead of silently ignoring.
func ResolveSessionRoots(cfg *UserConfig) []SessionRoot {
	raw := DefaultSessionRoots()
	if cfg != nil && cfg.Quota.SessionRoots != nil {
		raw = cfg.Quota.SessionRoots
	}
	if env := strings.TrimSpace(os.Getenv(SessionRootsEnv)); env != "" {
		raw = filepath.SplitList(env)
	}

	roots := make([]SessionRoot, 0, len(raw))
	for _, r := range raw {
		p := ExpandHome(strings.TrimSpace(r))
		if p == "" {
			continue
		}
		_, err := os.Stat(p)
		roots = append(roots, SessionRoot{Path: p, Exists: err == nil})
	}
	return roots
}

// ExistingSessionRoots filters resolved roots to those present on disk. These
// are the only paths a scan should walk; the rest are reportable skips.
func ExistingSessionRoots(roots []SessionRoot) []string {
	paths := make([]string, 0, len(roots))
	for _, r := range roots {
		if r.Exists {
			paths = append(paths, r.Path)
		}
	}
	return paths
}

// ExpandHome expands a leading "~" or "~/" to the current user's home
// directory. Any other path, or a home-less environment, is returned as-is.
func ExpandHome(path string) string {
	if path != "~" && !strings.HasPrefix(path, "~/") {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return path
	}
	if path == "~" {
		return home
	}
	return filepath.Join(home, path[2:])
}

// CollectorRootsEnv overrides collector.session_roots with an OS path-list
// separated set of roots (colon on Unix). Unset or empty falls back to config.
const CollectorRootsEnv = "TOKENBADGER_COLLECTOR_ROOTS"

// DefaultCollectorRoots returns the built-in usage-collector roots. The
// collector's roots are genuinely different from the quota session index's:
// it must also find agent-configuration homes ($HOME/.claude, /ctx/.codex, ...)
// and workspace homes (/workspace/.yolo/home) that quota.session_roots does not
// name, so reusing that key would silently drop them. Like DefaultSessionRoots,
// this default names both deployment layouts - the host reads trees under $HOME,
// the container jail mounts the same trees under /ctx plus /workspace, and
// /home/agent is the canonical agent home - with a leading "~" expanded at
// resolution time. Roots absent on the current host are reported and skipped, so
// one default is valid in both locations.
func DefaultCollectorRoots() []string {
	return []string{
		"~",
		"/home/agent",
		"/ctx",
		"/workspace",
	}
}

// CollectorRoot is one resolved collector root and whether it exists on disk.
type CollectorRoot struct {
	Path   string
	Exists bool
}

// ResolveCollectorRoots resolves the configured collector roots, in order,
// expanding a leading "~" to $HOME. Precedence is TOKENBADGER_COLLECTOR_ROOTS,
// then cfg.Collector.SessionRoots, then DefaultCollectorRoots. Nonexistent roots
// are kept with Exists=false so callers report instead of silently ignoring.
func ResolveCollectorRoots(cfg *UserConfig) []CollectorRoot {
	raw := DefaultCollectorRoots()
	if cfg != nil && cfg.Collector.SessionRoots != nil {
		raw = cfg.Collector.SessionRoots
	}
	if env := strings.TrimSpace(os.Getenv(CollectorRootsEnv)); env != "" {
		raw = filepath.SplitList(env)
	}

	roots := make([]CollectorRoot, 0, len(raw))
	for _, r := range raw {
		p := ExpandHome(strings.TrimSpace(r))
		if p == "" {
			continue
		}
		_, err := os.Stat(p)
		roots = append(roots, CollectorRoot{Path: p, Exists: err == nil})
	}
	return roots
}

// DefaultConfigPath returns the canonical path to the user configuration file.
// Priority:
// 1. $TOKENBADGER_CONFIG environment variable
// 2. $XDG_CONFIG_HOME/tokenbadger/config.json
// 3. ~/.config/tokenbadger/config.json
func DefaultConfigPath() (string, error) {
	if custom := os.Getenv("TOKENBADGER_CONFIG"); custom != "" {
		return custom, nil
	}

	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(xdg, "tokenbadger", "config.json"), nil
	}

	cfgDir, err := os.UserConfigDir()
	if err == nil && cfgDir != "" {
		return filepath.Join(cfgDir, "tokenbadger", "config.json"), nil
	}

	home := os.Getenv("HOME")
	if home == "" {
		return "", errors.New("cannot determine user config dir: neither HOME nor XDG_CONFIG_HOME set")
	}
	return filepath.Join(home, ".config", "tokenbadger", "config.json"), nil
}

// EnsureUserConfig loads the user configuration, automatically creating and initializing
// the configuration file with standard defaults if it does not already exist.
func EnsureUserConfig() (string, *UserConfig, error) {
	configMu.Lock()
	defer configMu.Unlock()

	path, err := DefaultConfigPath()
	if err != nil {
		return "", DefaultUserConfig(), err
	}

	cfg, justCreated, err := loadOrInit(path)
	if err != nil {
		return path, DefaultUserConfig(), err
	}
	_ = justCreated

	return path, cfg, nil
}

// LoadUserConfig reads and parses the configuration file at the given path.
func LoadUserConfig(path string) (*UserConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	cfg := DefaultUserConfig()
	if err := json.Unmarshal(data, cfg); err != nil {
		return nil, fmt.Errorf("parse config %q: %w", path, err)
	}

	applySanityDefaults(cfg)
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("config %q: %w", path, err)
	}
	return cfg, nil
}

// SaveUserConfig writes the user configuration to disk atomically.
func SaveUserConfig(path string, cfg *UserConfig) error {
	configMu.Lock()
	defer configMu.Unlock()

	if cfg == nil {
		return errors.New("cannot save nil config")
	}

	applySanityDefaults(cfg)

	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}
	data = append(data, '\n')

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("create config dir %q: %w", dir, err)
	}

	tmpFile := fmt.Sprintf("%s.tmp.%d", path, os.Getpid())
	if err := os.WriteFile(tmpFile, data, 0644); err != nil {
		return fmt.Errorf("write temp config %q: %w", tmpFile, err)
	}

	if err := os.Rename(tmpFile, path); err != nil {
		_ = os.Remove(tmpFile)
		return fmt.Errorf("replace config %q: %w", path, err)
	}

	return nil
}

func loadOrInit(path string) (*UserConfig, bool, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		cfg := DefaultUserConfig()
		if err := writeInitialConfig(path, cfg); err != nil {
			return cfg, false, err
		}
		return cfg, true, nil
	} else if err != nil {
		return nil, false, fmt.Errorf("read config %q: %w", path, err)
	}

	cfg := DefaultUserConfig()
	if err := json.Unmarshal(data, cfg); err != nil {
		return nil, false, fmt.Errorf("parse config %q: %w", path, err)
	}

	applySanityDefaults(cfg)
	return cfg, false, nil
}

func writeInitialConfig(path string, cfg *UserConfig) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("create config dir %q: %w", dir, err)
	}

	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal default config: %w", err)
	}
	data = append(data, '\n')

	tmpFile := fmt.Sprintf("%s.tmp.%d", path, os.Getpid())
	if err := os.WriteFile(tmpFile, data, 0644); err != nil {
		return fmt.Errorf("write default config: %w", err)
	}

	if err := os.Rename(tmpFile, path); err != nil {
		_ = os.Remove(tmpFile)
		return fmt.Errorf("replace config: %w", err)
	}

	return nil
}

func applySanityDefaults(cfg *UserConfig) {
	if cfg.Web.Port <= 0 || cfg.Web.Port > 65535 {
		cfg.Web.Port = DefaultPort
	}
	if cfg.Web.Host == "" {
		cfg.Web.Host = DefaultHost
	}
	if cfg.Web.AutoRefreshSec <= 0 {
		cfg.Web.AutoRefreshSec = 30
	}
	if cfg.OpenRouter.SyncIntervalMinutes <= 0 {
		cfg.OpenRouter.SyncIntervalMinutes = 15
	}
	if cfg.Quota.IntervalSec <= 0 {
		cfg.Quota.IntervalSec = 30
	}
	if cfg.Quota.SessionRoots == nil {
		cfg.Quota.SessionRoots = DefaultSessionRoots()
	}
	if cfg.Collector.SessionRoots == nil {
		cfg.Collector.SessionRoots = DefaultCollectorRoots()
	}
}

// GetField retrieves a config value by dot-notation key.
func (c *UserConfig) GetField(key string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "web.port", "port":
		return strconv.Itoa(c.Web.Port), nil
	case "web.host", "host":
		return c.Web.Host, nil
	case "web.auto_refresh_sec":
		return strconv.Itoa(c.Web.AutoRefreshSec), nil
	case "openrouter.auto_sync", "openrouter_auto_sync":
		return strconv.FormatBool(c.OpenRouter.AutoSync), nil
	case "openrouter.sync_interval_minutes":
		return strconv.Itoa(c.OpenRouter.SyncIntervalMinutes), nil
	case "openrouter.reconcile_on_sync":
		return strconv.FormatBool(c.OpenRouter.ReconcileOnSync), nil
	case "openrouter.since_hours":
		return strconv.Itoa(c.OpenRouter.SinceHours), nil
	case "quota.interval_sec":
		return strconv.Itoa(c.Quota.IntervalSec), nil
	case "quota.db_dir", "db_dir", "data_dir", "quota.data_dir":
		if c.Quota.DbDir != "" {
			return c.Quota.DbDir, nil
		}
		return c.Quota.DurableDir, nil
	case "quota.durable_dir":
		if c.Quota.DurableDir != "" {
			return c.Quota.DurableDir, nil
		}
		return c.Quota.DbDir, nil
	case "quota.session_roots":
		return strings.Join(c.Quota.SessionRoots, string(os.PathListSeparator)), nil
	case "quota.edge_attribution_path":
		return c.Quota.EdgeAttributionPath, nil
	case "tags.path":
		return c.Tags.Path, nil
	case "collector.session_roots":
		return strings.Join(c.Collector.SessionRoots, string(os.PathListSeparator)), nil
	default:
		return "", fmt.Errorf("unknown config key %q", key)
	}
}

// SetField updates a config value by dot-notation key.
func (c *UserConfig) SetField(key, value string) error {
	v := strings.TrimSpace(value)
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "web.port", "port":
		p, err := strconv.Atoi(v)
		if err != nil || p <= 0 || p > 65535 {
			return fmt.Errorf("invalid port %q: must be between 1 and 65535", v)
		}
		c.Web.Port = p
		return nil
	case "web.host", "host":
		if v == "" {
			return errors.New("host cannot be empty")
		}
		c.Web.Host = v
		return nil
	case "web.auto_refresh_sec":
		sec, err := strconv.Atoi(v)
		if err != nil || sec < 5 {
			return fmt.Errorf("invalid auto_refresh_sec %q: must be at least 5 seconds", v)
		}
		c.Web.AutoRefreshSec = sec
		return nil
	case "openrouter.auto_sync", "openrouter_auto_sync":
		b, err := strconv.ParseBool(v)
		if err != nil {
			return fmt.Errorf("invalid boolean %q (use true/false)", v)
		}
		c.OpenRouter.AutoSync = b
		return nil
	case "openrouter.sync_interval_minutes":
		min, err := strconv.Atoi(v)
		if err != nil || min < 1 {
			return fmt.Errorf("invalid sync_interval_minutes %q: must be at least 1 minute", v)
		}
		c.OpenRouter.SyncIntervalMinutes = min
		return nil
	case "openrouter.reconcile_on_sync":
		b, err := strconv.ParseBool(v)
		if err != nil {
			return fmt.Errorf("invalid boolean %q", v)
		}
		c.OpenRouter.ReconcileOnSync = b
		return nil
	case "openrouter.since_hours":
		h, err := strconv.Atoi(v)
		if err != nil || h < 1 {
			return fmt.Errorf("invalid since_hours %q", v)
		}
		c.OpenRouter.SinceHours = h
		return nil
	case "quota.interval_sec":
		sec, err := strconv.Atoi(v)
		if err != nil || sec < 1 {
			return fmt.Errorf("invalid interval_sec %q", v)
		}
		c.Quota.IntervalSec = sec
		return nil
	case "quota.db_dir", "db_dir", "data_dir", "quota.data_dir":
		c.Quota.DbDir = v
		return nil
	case "quota.durable_dir":
		c.Quota.DurableDir = v
		return nil
	case "quota.session_roots":
		c.Quota.SessionRoots = filepath.SplitList(v)
		return nil
	case "quota.edge_attribution_path":
		c.Quota.EdgeAttributionPath = v
		return nil
	case "tags.path":
		c.Tags.Path = v
		return nil
	case "collector.session_roots":
		c.Collector.SessionRoots = filepath.SplitList(v)
		return nil
	default:
		return fmt.Errorf("unknown config key %q", key)
	}
}
