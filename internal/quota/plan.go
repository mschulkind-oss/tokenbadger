package quota

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/mschulkind-oss/tokenbadger/internal/config"
)

// RateCard defines reference per-million token pricing for cost calculations.
type RateCard struct {
	InputPerMillion  float64 `json:"input_per_million"`
	CachedPerMillion float64 `json:"cached_per_million"`
	OutputPerMillion float64 `json:"output_per_million"`
}

// Plan defines a supported LLM quota / subscription tracking target.
type Plan struct {
	ID            string              `json:"id"`
	Name          string              `json:"name"`
	Vendor        string              `json:"vendor"`
	Enabled       bool                `json:"enabled"`
	PlanType      string              `json:"plan_type"`
	WindowMinutes int                 `json:"window_minutes"`
	ModelRates    map[string]RateCard `json:"model_rates"`
	DefaultRates  RateCard            `json:"default_rates"`
}

// Config stores user-configured plan states and paths.
type Config struct {
	Plans       map[string]*Plan `json:"plans"`
	IntervalSec int              `json:"interval_sec"`
	DurableDir  string           `json:"durable_dir"`
}

// DefaultPlans returns built-in configurations for supported plans.
func DefaultPlans() map[string]*Plan {
	return map[string]*Plan{
		"openai-codex": {
			ID:            "openai-codex",
			Name:          "OpenAI Codex Subscription",
			Vendor:        "openai",
			Enabled:       true,
			PlanType:      "pro",
			WindowMinutes: 300,
			ModelRates: map[string]RateCard{
				"gpt-6-astra": {InputPerMillion: 10.0, CachedPerMillion: 1.0, OutputPerMillion: 50.0},
				"gpt-6.1-sol": {InputPerMillion: 2.0, CachedPerMillion: 0.10, OutputPerMillion: 10.0},
				"gpt-6-luna":  {InputPerMillion: 0.10, CachedPerMillion: 0.01, OutputPerMillion: 0.50},
			},
			DefaultRates: RateCard{InputPerMillion: 2.0, CachedPerMillion: 0.10, OutputPerMillion: 10.0},
		},
		"antigravity": {
			ID:            "antigravity",
			Name:          "Google Antigravity Quota",
			Vendor:        "antigravity",
			Enabled:       true,
			PlanType:      "agy",
			WindowMinutes: 300,
			ModelRates: map[string]RateCard{
				"gemini-2.5-pro":   {InputPerMillion: 1.25, CachedPerMillion: 0.30, OutputPerMillion: 5.0},
				"gemini-2.5-flash": {InputPerMillion: 0.075, CachedPerMillion: 0.01875, OutputPerMillion: 0.30},
			},
			DefaultRates: RateCard{InputPerMillion: 1.25, CachedPerMillion: 0.30, OutputPerMillion: 5.0},
		},
		"openrouter": {
			ID:            "openrouter",
			Name:          "OpenRouter Pay-as-you-go Credit Floor",
			Vendor:        "openrouter",
			Enabled:       true,
			PlanType:      "credits",
			WindowMinutes: 0,
			ModelRates: map[string]RateCard{
				"deepseek/deepseek-v4.1-flash:floor": {InputPerMillion: 0.147, CachedPerMillion: 0.00294, OutputPerMillion: 0.588},
				"deepseek/deepseek-v4.1-flash:nitro": {InputPerMillion: 0.300, CachedPerMillion: 0.00600, OutputPerMillion: 1.200},
			},
			DefaultRates: RateCard{InputPerMillion: 0.147, CachedPerMillion: 0.00294, OutputPerMillion: 0.588},
		},
		"deepseek": {
			ID:            "deepseek",
			Name:          "DeepSeek Prepaid Balance",
			Vendor:        "deepseek",
			Enabled:       true,
			PlanType:      "prepaid",
			WindowMinutes: 0,
			ModelRates: map[string]RateCard{
				"deepseek-chat":     {InputPerMillion: 0.14, CachedPerMillion: 0.014, OutputPerMillion: 0.28},
				"deepseek-reasoner": {InputPerMillion: 0.55, CachedPerMillion: 0.14, OutputPerMillion: 2.19},
			},
			DefaultRates: RateCard{InputPerMillion: 0.14, CachedPerMillion: 0.014, OutputPerMillion: 0.28},
		},
		"anthropic-claude": {
			ID:            "anthropic-claude",
			Name:          "Anthropic Claude Subscription",
			Vendor:        "anthropic",
			Enabled:       true,
			PlanType:      "pro",
			WindowMinutes: 300,
			ModelRates: map[string]RateCard{
				"claude-3-7-sonnet": {InputPerMillion: 3.0, CachedPerMillion: 0.30, OutputPerMillion: 15.0},
				"claude-3-5-haiku":  {InputPerMillion: 0.80, CachedPerMillion: 0.08, OutputPerMillion: 4.0},
			},
			DefaultRates: RateCard{InputPerMillion: 3.0, CachedPerMillion: 0.30, OutputPerMillion: 15.0},
		},
		"metamuse-coder": {
			ID:            "metamuse-coder",
			Name:          "Meta Muse Coder Subscription",
			Vendor:        "metamuse",
			Enabled:       true,
			PlanType:      "mimo-coder",
			WindowMinutes: 300,
			ModelRates: map[string]RateCard{
				"metamuse/mimo":        {InputPerMillion: 0.20, CachedPerMillion: 0.005, OutputPerMillion: 0.80},
				"metamuse/mimo-coder":  {InputPerMillion: 0.20, CachedPerMillion: 0.005, OutputPerMillion: 0.80},
				"meta-muse/muse-coder": {InputPerMillion: 0.25, CachedPerMillion: 0.006, OutputPerMillion: 0.90},
			},
			DefaultRates: RateCard{InputPerMillion: 0.20, CachedPerMillion: 0.005, OutputPerMillion: 0.80},
		},
	}
}

// Registry manages loaded plans with thread-safe updates and persistence.
type Registry struct {
	mu           sync.RWMutex
	configPath   string
	configExists bool
	config       *Config
}

// NewRegistry loads or initializes the plan registry from the specified config path.
func NewRegistry(configPath string) (*Registry, error) {
	if configPath == "" {
		configPath = DefaultConfigPath()
	}

	reg := &Registry{
		configPath: configPath,
		config: &Config{
			Plans:       DefaultPlans(),
			IntervalSec: 30,
			DurableDir:  resolveDurableDir(),
		},
	}

	if err := reg.load(); err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("failed to load quota config %q: %w", configPath, err)
	}

	return reg, nil
}

// LoadRegistryStrict loads the plan registry from configPath and fails if the
// file is missing or corrupt, naming configPath in the error.
func LoadRegistryStrict(configPath string) (*Registry, error) {
	reg, err := NewRegistry(configPath)
	if err != nil {
		return nil, err
	}
	if !reg.ConfigExists() {
		return nil, fmt.Errorf("missing quota config %q: an unnamed plan set is a configuration error", reg.ConfigPath())
	}
	return reg, nil
}

// ConfigExists reports whether the registry was loaded from or saved to an
// existing quota_config.json file on disk.
func (r *Registry) ConfigExists() bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.configExists
}

// ConfigPath returns the path to the registry's quota_config.json file.
func (r *Registry) ConfigPath() string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.configPath
}

// DefaultConfigPath returns the canonical path for quota configuration.
func DefaultConfigPath() string {
	durable := resolveDurableDir()
	return filepath.Join(durable, "quota_config.json")
}

func resolveDurableDir() string {
	var cfg *config.UserConfig
	if path, err := config.DefaultConfigPath(); err == nil {
		if loaded, err := config.LoadUserConfig(path); err == nil {
			cfg = loaded
		}
	}
	dir, _ := config.ResolveDurableDir("", cfg)
	return dir
}

func (r *Registry) load() error {
	r.mu.Lock()
	defer r.mu.Unlock()

	data, err := os.ReadFile(r.configPath)
	if err != nil {
		return err
	}

	var diskConfig Config
	if err := json.Unmarshal(data, &diskConfig); err != nil {
		return err
	}

	if diskConfig.IntervalSec > 0 {
		r.config.IntervalSec = diskConfig.IntervalSec
	}
	if diskConfig.DurableDir != "" {
		r.config.DurableDir = diskConfig.DurableDir
	}

	// Merge plans, preserving defaults for missing fields
	for id, p := range diskConfig.Plans {
		if existing, ok := r.config.Plans[id]; ok {
			existing.Enabled = p.Enabled
			if p.PlanType != "" {
				existing.PlanType = p.PlanType
			}
			if p.WindowMinutes > 0 {
				existing.WindowMinutes = p.WindowMinutes
			}
		} else {
			r.config.Plans[id] = p
		}
	}

	r.configExists = true
	return nil
}

// Save persists the current plan configuration to disk.
func (r *Registry) Save() error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if err := os.MkdirAll(filepath.Dir(r.configPath), 0755); err != nil {
		return err
	}

	data, err := json.MarshalIndent(r.config, "", "  ")
	if err != nil {
		return err
	}

	tmpFile := fmt.Sprintf("%s.tmp.%d", r.configPath, os.Getpid())
	if err := os.WriteFile(tmpFile, data, 0644); err != nil {
		return err
	}

	if err := os.Rename(tmpFile, r.configPath); err != nil {
		return err
	}
	r.configExists = true
	return nil
}

// Get returns a plan by ID, supporting common aliases like "muse" -> "metamuse-coder".
func (r *Registry) Get(id string) (*Plan, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if p, ok := r.config.Plans[id]; ok {
		return p, true
	}
	if strings.EqualFold(id, "muse") || strings.EqualFold(id, "muse-code") {
		p, ok := r.config.Plans["metamuse-coder"]
		return p, ok
	}
	return nil, false
}

// WindowMinutes returns the effective configured window for planID: the
// registry plan's value when present (including any user override persisted in
// quota_config.json), otherwise the built-in DefaultPlans window, and 0 for
// unknown/dynamic plans. The id is normalized first so aliases (muse-code,
// openai, anthropic) resolve the registered plan instead of 0.
func (r *Registry) WindowMinutes(planID string) int {
	planID = NormalizePlanID(planID)
	if p, ok := r.Get(planID); ok && p != nil {
		return p.WindowMinutes
	}
	return builtinWindowMinutes(planID)
}

// List returns all registered plans sorted by ID.
func (r *Registry) List() []*Plan {
	r.mu.RLock()
	defer r.mu.RUnlock()

	var list []*Plan
	for _, p := range r.config.Plans {
		list = append(list, p)
	}
	sort.Slice(list, func(i, j int) bool {
		return list[i].ID < list[j].ID
	})
	return list
}

// SetEnabled toggles a plan's active status.
func (r *Registry) SetEnabled(id string, enabled bool) error {
	r.mu.Lock()
	p, ok := r.config.Plans[id]
	if !ok {
		r.mu.Unlock()
		return fmt.Errorf("plan %q not found", id)
	}
	p.Enabled = enabled
	r.mu.Unlock()

	return r.Save()
}

// EnabledPlans returns all active plans.
func (r *Registry) EnabledPlans() []*Plan {
	r.mu.RLock()
	defer r.mu.RUnlock()

	var list []*Plan
	for _, p := range r.config.Plans {
		if p.Enabled {
			list = append(list, p)
		}
	}
	sort.Slice(list, func(i, j int) bool {
		return list[i].ID < list[j].ID
	})
	return list
}

// CollectablePlans returns the enabled plans ai-usagebar currently enables.
// ai-usagebar's config is the source of truth for which vendors exist: a plan
// whose vendor is missing from the config, or whose section is disabled, is
// excluded so the daemon does not poll it, health does not evaluate it, and
// the API does not present it as an active plan. The ai-usagebar config is
// resolved on every call (short TTL cache, see LoadAIUsageBarConfig), so
// removing a vendor takes effect without a restart and adding it back resumes
// collection; an unreadable config leaves the enabled set unchanged
// (fail-safe, see FilterCollectablePlans).
func (r *Registry) CollectablePlans() []*Plan {
	cfg, _ := LoadAIUsageBarConfig()
	return FilterCollectablePlans(r.EnabledPlans(), cfg)
}

// IntervalSec returns the configured quota watch poll interval in seconds
// (loaded from quota_config.json; 30 when unconfigured).
func (r *Registry) IntervalSec() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.config.IntervalSec
}

// DurableDir returns the configured durable storage directory.
func (r *Registry) DurableDir() string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.config.DurableDir
}

// SetDurableDir sets the durable storage directory.
func (r *Registry) SetDurableDir(dir string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.config.DurableDir = dir
}

// FindByVendor searches for an active or configured plan matching the vendor slug or plan ID.
func (r *Registry) FindByVendor(vendor string) (*Plan, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, p := range r.config.Plans {
		if strings.EqualFold(p.Vendor, vendor) || strings.EqualFold(p.ID, vendor) {
			return p, true
		}
	}
	if strings.EqualFold(vendor, "muse") || strings.EqualFold(vendor, "muse-code") {
		for _, p := range r.config.Plans {
			if strings.EqualFold(p.Vendor, "metamuse") || strings.EqualFold(p.ID, "metamuse-coder") {
				return p, true
			}
		}
	}
	return nil, false
}
