package quota

import (
	"os"
	"path/filepath"
	"testing"
)

// TestMain pins the ambient ai-usagebar config to an empty file for the whole
// package. Collection and plan-health consult ai-usagebar's config as the
// source of truth (see FilterCollectablePlans); without this pin a host
// config.toml discovered under /ctx would make every plan-collection test
// depend on the machine it runs on. Tests that need a specific config set
// AI_USAGEBAR_CONFIG themselves and reset the resolver cache.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "quota-aiusagebar")
	if err != nil {
		panic(err)
	}
	empty := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(empty, nil, 0o644); err != nil {
		panic(err)
	}
	os.Setenv("AI_USAGEBAR_CONFIG", empty)
	ResetAIUsageBarConfigCacheForTest()
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}
