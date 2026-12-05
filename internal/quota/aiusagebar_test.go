package quota

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseAIUsageBarTOML(t *testing.T) {
	sampleTOML := []byte(`
# Global UI settings
[ui]
primary = "openai"

# Providers
[anthropic]
enabled = false

[antigravity]
enabled = true

[openai]
enabled = true

[zai]
enabled = false

[openrouter]
enabled = true

[deepseek]
enabled = false

[muse]
enabled = true
`)

	parsed := ParseAIUsageBarTOML(sampleTOML)

	expected := map[string]bool{
		"anthropic":   false,
		"antigravity": true,
		"openai":      true,
		"zai":         false,
		"openrouter":  true,
		"deepseek":    false,
		"muse":        true,
	}

	for vendor, want := range expected {
		got, exists := parsed[vendor]
		if !exists {
			t.Errorf("expected vendor %s to exist in parsed TOML", vendor)
		} else if got != want {
			t.Errorf("vendor %s: got enabled=%v, want %v", vendor, got, want)
		}
	}
}

func TestIsPlanEnabledInAIUsageBar(t *testing.T) {
	cfg := &AIUsageBarConfig{
		SourcePath: "/test/config.toml",
		Vendors: map[string]AIUsageBarVendorStatus{
			"openai":      {Vendor: "openai", Enabled: true},
			"antigravity": {Vendor: "antigravity", Enabled: true},
			"openrouter":  {Vendor: "openrouter", Enabled: true},
			"muse":        {Vendor: "muse", Enabled: true},
			"anthropic":   {Vendor: "anthropic", Enabled: false},
			"deepseek":    {Vendor: "deepseek", Enabled: false},
			"zai":         {Vendor: "zai", Enabled: false},
		},
	}

	tests := []struct {
		PlanID   string
		Vendor   string
		Expected bool
	}{
		{"openai-codex", "openai", true},
		{"metamuse-coder", "metamuse", true},
		{"metamuse-coder", "muse", true},
		{"openrouter", "openrouter", true},
		{"antigravity", "antigravity", true},
		{"anthropic-claude", "anthropic", false},
		{"deepseek", "deepseek", false},
		{"unknown-vendor", "unknown", false}, // not in AI usage bar -> considered non-existent
	}

	for _, tc := range tests {
		got := IsPlanEnabledInAIUsageBar(tc.PlanID, tc.Vendor, cfg)
		if got != tc.Expected {
			t.Errorf("plan %s (vendor %s): got enabled=%v, want %v", tc.PlanID, tc.Vendor, got, tc.Expected)
		}
	}

	// When config is nil, fallback allows all plans
	if !IsPlanEnabledInAIUsageBar("openai-codex", "openai", nil) {
		t.Errorf("expected nil config fallback to return true")
	}
}

func TestFindAIUsageBarConfigFileDiscovery(t *testing.T) {
	tmpDir := t.TempDir()
	cfgFile := filepath.Join(tmpDir, "config.toml")
	_ = os.WriteFile(cfgFile, []byte("[openai]\nenabled=true\n"), 0644)

	t.Setenv("AI_USAGEBAR_CONFIG", cfgFile)
	found := FindAIUsageBarConfigFile()
	if found != cfgFile {
		t.Errorf("expected FindAIUsageBarConfigFile to find %s via AI_USAGEBAR_CONFIG, got %s", cfgFile, found)
	}
}
