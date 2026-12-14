package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
)

// TestMain isolates TOKENBADGER_DB_DIR to a temp directory for the whole package.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "tokenbadger-test")
	if err != nil {
		panic(err)
	}
	dbDir := filepath.Join(dir, "db")
	if err := os.MkdirAll(dbDir, 0o755); err != nil {
		panic(err)
	}
	os.Setenv("TOKENBADGER_DB_DIR", dbDir)
	// Tests must never scan the machine's real agent session stores: that
	// made one web test take minutes. Tests that need evidence override
	// exploreScan with a fixture (and restore this stub).
	exploreScan = func(cacheDir string) local.Result {
		return local.Scan(local.Options{CacheDir: cacheDir, NoDefaults: true})
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}
