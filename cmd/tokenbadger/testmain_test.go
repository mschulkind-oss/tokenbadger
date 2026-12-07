package main

import (
	"os"
	"path/filepath"
	"testing"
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
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}
