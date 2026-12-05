package quota

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// AIUsageBarVendorStatus tracks whether a vendor is enabled in AI Usage Bar.
type AIUsageBarVendorStatus struct {
	Vendor   string `json:"vendor"`
	Enabled  bool   `json:"enabled"`
	PlanID   string `json:"plan_id,omitempty"`
	PlanName string `json:"plan_name,omitempty"`
}

// AIUsageBarConfig holds the resolved status of vendors configured in ai-usagebar.
type AIUsageBarConfig struct {
	SourcePath string                            `json:"source_path"`
	Vendors    map[string]AIUsageBarVendorStatus `json:"vendors"`
}

var (
	aiUsageBarConfigMu   sync.RWMutex
	cachedAIUsageBarCfg  *AIUsageBarConfig
	cachedAIUsageBarTime time.Time
	aiUsageBarCacheTTL   = 5 * time.Second
)

// FindAIUsageBarConfigFile discovers the active config.toml for ai-usagebar.
func FindAIUsageBarConfigFile() string {
	// 1. Explicit environment variable
	if env := os.Getenv("AI_USAGEBAR_CONFIG"); env != "" {
		if fi, err := os.Stat(env); err == nil && !fi.IsDir() {
			return env
		}
	}

	// 2. User home and XDG config paths
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		p := filepath.Join(xdg, "ai-usagebar", "config.toml")
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p
		}
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		p := filepath.Join(home, ".config", "ai-usagebar", "config.toml")
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p
		}
	}

	// 3. Host machine-specific dotfiles in context mount (e.g. /ctx/.dotfiles/host-*/config/ai-usagebar/config.toml)
	if matches, err := filepath.Glob("/ctx/.dotfiles/host-*/config/ai-usagebar/config.toml"); err == nil && len(matches) > 0 {
		return matches[0]
	}

	// 4. Shared dotfiles in context mount
	sharedDotfiles := "/ctx/.dotfiles/config/ai-usagebar/config.toml"
	if fi, err := os.Stat(sharedDotfiles); err == nil && !fi.IsDir() {
		return sharedDotfiles
	}

	return ""
}

// ParseAIUsageBarTOML parses a TOML configuration document to extract vendor enabled states.
func ParseAIUsageBarTOML(data []byte) map[string]bool {
	result := make(map[string]bool)
	scanner := bufio.NewScanner(bytes.NewReader(data))

	currentSection := ""

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		// Strip comments
		if idx := strings.Index(line, "#"); idx >= 0 {
			line = strings.TrimSpace(line[:idx])
		}
		if line == "" {
			continue
		}

		// Section header [section]
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section := strings.TrimSpace(line[1 : len(line)-1])
			currentSection = strings.ToLower(section)
			continue
		}

		// Key-value pair: key = value
		if currentSection != "" && strings.Contains(line, "=") {
			parts := strings.SplitN(line, "=", 2)
			key := strings.ToLower(strings.TrimSpace(parts[0]))
			val := strings.ToLower(strings.TrimSpace(parts[1]))

			if key == "enabled" {
				if val == "true" || val == "1" || val == "yes" {
					result[currentSection] = true
				} else if val == "false" || val == "0" || val == "no" {
					result[currentSection] = false
				}
			}
		}
	}

	return result
}

// ResetAIUsageBarConfigCacheForTest clears the process-global config cache
// so a test that changes AI_USAGEBAR_CONFIG is not served (or does not leak)
// a config resolved under another test's environment. Test support only.
func ResetAIUsageBarConfigCacheForTest() {
	aiUsageBarConfigMu.Lock()
	defer aiUsageBarConfigMu.Unlock()
	cachedAIUsageBarCfg = nil
	cachedAIUsageBarTime = time.Time{}
}

// LoadAIUsageBarConfig resolves vendor enabled flags from config.toml or CLI execution.
func LoadAIUsageBarConfig() (*AIUsageBarConfig, error) {
	aiUsageBarConfigMu.Lock()
	defer aiUsageBarConfigMu.Unlock()

	if cachedAIUsageBarCfg != nil && time.Since(cachedAIUsageBarTime) < aiUsageBarCacheTTL {
		return cachedAIUsageBarCfg, nil
	}

	cfg := &AIUsageBarConfig{
		Vendors: make(map[string]AIUsageBarVendorStatus),
	}

	// 1. Try reading config.toml
	cfgPath := FindAIUsageBarConfigFile()
	if cfgPath != "" {
		data, err := os.ReadFile(cfgPath)
		if err == nil {
			cfg.SourcePath = cfgPath
			parsed := ParseAIUsageBarTOML(data)
			for vendor, enabled := range parsed {
				cfg.Vendors[vendor] = AIUsageBarVendorStatus{
					Vendor:  vendor,
					Enabled: enabled,
				}
			}
			cachedAIUsageBarCfg = cfg
			cachedAIUsageBarTime = time.Now()
			return cfg, nil
		}
	}

	// 2. Fallback: Query ai-usagebar binary if available
	bin := findAIUsageBarBinary()
	if bin != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, bin, "usage", "--json")
		if out, err := cmd.Output(); err == nil && len(out) > 0 {
			var obj map[string]any
			if json.Unmarshal(out, &obj) == nil {
				if entries, ok := obj["entries"].([]any); ok {
					cfg.SourcePath = bin
					for _, e := range entries {
						if em, ok := e.(map[string]any); ok {
							id, _ := em["id"].(string)
							if id == "" {
								id, _ = em["name"].(string)
							}
							if id != "" {
								v := strings.ToLower(id)
								cfg.Vendors[v] = AIUsageBarVendorStatus{
									Vendor:  v,
									Enabled: true,
								}
							}
						}
					}
					cachedAIUsageBarCfg = cfg
					cachedAIUsageBarTime = time.Now()
					return cfg, nil
				}
			}
		}
	}

	if len(cfg.Vendors) == 0 {
		return nil, errors.New("no ai-usagebar configuration or binary found")
	}

	cachedAIUsageBarCfg = cfg
	cachedAIUsageBarTime = time.Now()
	return cfg, nil
}

// aiUsageBarVendorMuse is the Meta Muse Coder vendor key ai-usagebar accepts.
// Upstream's config schema wants `muse-code` and rejects `muse`, so this is
// the only value we ever REQUEST. Legacy spellings (`muse`, `metamuse`) stay
// readable via aiUsageBarVendorAliases so a host config that still says `muse`
// keeps working.
const aiUsageBarVendorMuse = "muse-code"

// aiUsageBarVendorAliases returns every config key that may name the Meta Muse
// Coder vendor, canonical first. Read-side only: MapPlanToAIUsageBarVendor
// always returns the canonical aiUsageBarVendorMuse for requests.
func aiUsageBarVendorAliases(vKey string) []string {
	if vKey == aiUsageBarVendorMuse || vKey == "muse" || vKey == "metamuse" {
		return []string{aiUsageBarVendorMuse, "muse", "metamuse"}
	}
	return nil
}

// MapPlanToAIUsageBarVendor maps internal plan IDs and vendors to ai-usagebar vendor keys.
func MapPlanToAIUsageBarVendor(planID, vendor string) string {
	normPlan := strings.ToLower(planID)
	normVendor := strings.ToLower(vendor)

	switch {
	case normPlan == "openai-codex" || normVendor == "openai":
		return "openai"
	case normPlan == "metamuse-coder" || normVendor == "metamuse" || normVendor == "muse" || normVendor == aiUsageBarVendorMuse:
		return aiUsageBarVendorMuse
	case normPlan == "openrouter" || normVendor == "openrouter":
		return "openrouter"
	case normPlan == "antigravity" || normVendor == "antigravity":
		return "antigravity"
	case normPlan == "anthropic-claude" || normVendor == "anthropic":
		return "anthropic"
	case normPlan == "deepseek" || normVendor == "deepseek":
		return "deepseek"
	case normPlan == "zai" || normVendor == "zai":
		return "zai"
	default:
		if normVendor != "" {
			return normVendor
		}
		return normPlan
	}
}

// IsPlanEnabledInAIUsageBar checks whether a plan is enabled in the provided AI Usage Bar configuration.
// If cfg is nil or has no vendors configured, it returns true as a fallback so unconfigured setups continue to function.
func IsPlanEnabledInAIUsageBar(planID, vendor string, cfg *AIUsageBarConfig) bool {
	if cfg == nil || len(cfg.Vendors) == 0 {
		return true
	}

	vKey := MapPlanToAIUsageBarVendor(planID, vendor)

	// Direct match by vendor key
	if status, exists := cfg.Vendors[vKey]; exists {
		return status.Enabled
	}

	// Meta Muse Coder may be spelled `muse-code` (upstream), `muse` or
	// `metamuse` (legacy) in a host config; accept any of them on read.
	for _, alias := range aiUsageBarVendorAliases(vKey) {
		if status, exists := cfg.Vendors[alias]; exists {
			return status.Enabled
		}
	}

	// Secondary check: plan ID directly
	if status, exists := cfg.Vendors[strings.ToLower(planID)]; exists {
		return status.Enabled
	}

	// If AI Usage Bar config exists and the plan is not declared in it, the subscription is considered non-existent.
	return false
}

// PlanCollection splits one plan set by the ai-usagebar collection gate:
// Collectable is what the config enables (the daemon polls it and the read
// surfaces report it), Excluded is the known-but-not-enabled complement, and
// ConfigSource names the resolved config file that decided the split. A read
// surface uses this so a shrunken vendor set is NAMED instead of silently
// collecting less; a nil or vendor-less config excludes nothing (fail-safe,
// see FilterCollectablePlans), so Excluded is empty there while ConfigSource
// may still name the file that was read.
type PlanCollection struct {
	Collectable  []*Plan
	Excluded     []*Plan
	ConfigSource string
}

// PlanCollectionFor resolves ai-usagebar's config once and splits plans by it.
func PlanCollectionFor(plans []*Plan) PlanCollection {
	cfg, _ := LoadAIUsageBarConfig()
	return planCollectionForConfig(plans, cfg)
}

// planCollectionForConfig is the single resolution point behind
// FilterCollectablePlans and PlanCollectionFor: one pass decides both halves,
// so the collectable set and the excluded set can never disagree.
func planCollectionForConfig(plans []*Plan, cfg *AIUsageBarConfig) PlanCollection {
	out := PlanCollection{}
	if cfg != nil {
		out.ConfigSource = cfg.SourcePath
	}
	if cfg == nil || len(cfg.Vendors) == 0 {
		out.Collectable = plans
		return out
	}
	for _, p := range plans {
		if p == nil {
			continue
		}
		if IsPlanEnabledInAIUsageBar(p.ID, p.Vendor, cfg) {
			out.Collectable = append(out.Collectable, p)
		} else {
			out.Excluded = append(out.Excluded, p)
		}
	}
	return out
}

// FilterCollectablePlans returns the plans ai-usagebar currently enables for
// collection. ai-usagebar's config is the source of truth for which vendors
// exist, so a plan whose vendor is absent from the config, or whose section is
// disabled, is dropped at the single point where collection resolves its
// targets instead of deleting the plan (the vendor can come back). A nil
// config, or one with no vendor sections, returns the input unchanged: an
// unreadable or unconfigured source must never silently disable collection
// (fail-safe, never fail-shut).
func FilterCollectablePlans(plans []*Plan, cfg *AIUsageBarConfig) []*Plan {
	return planCollectionForConfig(plans, cfg).Collectable
}

// filterCollectablePlanIDs splits ids by the same gate: the collectable ids and
// the ids it drops. A nil or vendor-less config keeps every id collectable and
// excludes none (fail-safe).
func filterCollectablePlanIDs(ids []string, cfg *AIUsageBarConfig, vendorFor func(string) string) (collectable, excluded []string) {
	if cfg == nil || len(cfg.Vendors) == 0 {
		return ids, nil
	}
	for _, id := range ids {
		canon := NormalizePlanID(id)
		vendor := canon
		if vendorFor != nil {
			if v := vendorFor(canon); v != "" {
				vendor = v
			}
		}
		if IsPlanEnabledInAIUsageBar(canon, vendor, cfg) {
			collectable = append(collectable, id)
		} else {
			excluded = append(excluded, id)
		}
	}
	return collectable, excluded
}

// FilterCollectablePlanIDs is FilterCollectablePlans for read paths that hold
// only plan IDs: it drops IDs whose vendor cfg does not enable, so health is
// never evaluated (nor reported failing) for a plan that is not collected.
// vendorFor resolves an ID's vendor (legacy spellings collapse onto the
// registered id first); nil, or an empty result, maps via
// MapPlanToAIUsageBarVendor. A nil config, or one with no vendor sections,
// returns the input unchanged (fail-safe).
func FilterCollectablePlanIDs(ids []string, cfg *AIUsageBarConfig, vendorFor func(string) string) []string {
	collectable, _ := filterCollectablePlanIDs(ids, cfg, vendorFor)
	return collectable
}

// AIUsageBarConfigFingerprint pins the resolved ai-usagebar config file at the
// instant a probe ran: path, mtime, size and content SHA-256. Recording it on
// every probe attempt makes a config edit visible in the same debug row as the
// failure it caused (the 2026-10-16 metamuse outage was a bad `[muse]` section).
type AIUsageBarConfigFingerprint struct {
	Path   string `json:"path,omitempty"`
	Mtime  string `json:"mtime,omitempty"`
	Size   int64  `json:"size,omitempty"`
	SHA256 string `json:"sha256,omitempty"`
}

// aiUsageBarConfigFingerprint stats and hashes FindAIUsageBarConfigFile's
// result. It bypasses the LoadAIUsageBarConfig cache deliberately: the whole
// point is to see the file as it is at probe time. A missing/unreadable file
// yields nil (the record simply omits the block).
func aiUsageBarConfigFingerprint() *AIUsageBarConfigFingerprint {
	path := FindAIUsageBarConfigFile()
	if path == "" {
		return nil
	}
	fi, err := os.Stat(path)
	if err != nil || fi.IsDir() {
		return nil
	}
	fp := &AIUsageBarConfigFingerprint{
		Path:  path,
		Mtime: fi.ModTime().UTC().Format(time.RFC3339Nano),
		Size:  fi.Size(),
	}
	if data, err := os.ReadFile(path); err == nil {
		sum := sha256.Sum256(data)
		fp.SHA256 = hex.EncodeToString(sum[:])
	}
	return fp
}
