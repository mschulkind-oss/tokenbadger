package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/mschulkind-oss/tokenbadger/internal/quota"
)

// TestMain pins the ambient ai-usagebar config to an empty file for the whole
// package. Collection and plan-health consult ai-usagebar's config as the
// source of truth (see quota.FilterCollectablePlans); without this pin a host
// config.toml discovered under /ctx would make the edges/current-quota/doctor
// tests depend on the machine they run on. Tests that need a specific config
// set AI_USAGEBAR_CONFIG themselves and reset the resolver cache.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "tokenbadger-aiusagebar")
	if err != nil {
		panic(err)
	}
	empty := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(empty, nil, 0o644); err != nil {
		panic(err)
	}
	dbDir := filepath.Join(dir, "db")
	if err := os.MkdirAll(dbDir, 0o755); err != nil {
		panic(err)
	}
	os.Setenv("TOKENBADGER_DB_DIR", dbDir)
	os.Setenv("AI_USAGEBAR_CONFIG", empty)
	quota.ResetAIUsageBarConfigCacheForTest()
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}
