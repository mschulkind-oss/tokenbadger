package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger"
)

func TestCheckWireTap(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

	t.Run("non-linux PASS", func(t *testing.T) {
		res := checkWireTapWith(ctx, wireTapEnv{
			goos: "darwin",
		})
		if res.Name != "wire-tap" || res.RawCode != StatusPass {
			t.Fatalf("unexpected result: %+v", res)
		}
		if !strings.Contains(res.Details, "darwin") {
			t.Fatalf("expected goos in details: %q", res.Details)
		}
	})

	t.Run("linux uninstalled PASS", func(t *testing.T) {
		stateDir := t.TempDir()
		res := checkWireTapWith(ctx, wireTapEnv{
			goos:        "linux",
			now:         func() time.Time { return now },
			stateDir:    stateDir,
			lookPath:    func(string) (string, error) { return "", errors.New("not found") },
			yeetdActive: func(context.Context) bool { return false },
			unitExists:  func() bool { return false },
		})
		if res.RawCode != StatusPass || !strings.Contains(res.Details, "not installed") {
			t.Fatalf("unexpected result: %+v", res)
		}
	})

	t.Run("linux active fresh PASS with 7d coverage", func(t *testing.T) {
		stateDir := t.TempDir()
		wirePath := filepath.Join(stateDir, "wire-usage.jsonl")
		if err := os.WriteFile(wirePath, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		modTime := now.Add(-2 * time.Hour)
		if err := os.Chtimes(wirePath, modTime, modTime); err != nil {
			t.Fatal(err)
		}
		res := checkWireTapWith(ctx, wireTapEnv{
			goos:        "linux",
			now:         func() time.Time { return now },
			stateDir:    stateDir,
			lookPath:    func(string) (string, error) { return "/usr/local/bin/yeetd", nil },
			yeetdActive: func(context.Context) bool { return true },
			unitExists:  func() bool { return true },
			readCoverage: func(context.Context, string, int64, int64) (ledger.WireCoverageSummary, bool) {
				return ledger.WireCoverageSummary{
					Total:              10,
					Matched:            8,
					CoveragePct:        80.0,
					TranscriptTotal:    12,
					TranscriptCaptured: 8,
					TranscriptMissed:   4,
					WireCapturePct:     66.7,
					TokenDriftCount:    1,
					TokenDriftMaxDelta: 25,
				}, true
			},
		})
		if res.RawCode != StatusPass {
			t.Fatalf("expected PASS, got %+v", res)
		}
		if !strings.Contains(res.Details, "80.0%") || !strings.Contains(res.Details, "2h0m0s ago") {
			t.Fatalf("expected freshness and 7d coverage in details: %q", res.Details)
		}
		if !strings.Contains(res.Details, "transcript->wire 66.7% (8/12 captured)") || !strings.Contains(res.Details, "token drift: 1 (max_delta=25)") {
			t.Fatalf("expected transcript->wire and token drift in details: %q", res.Details)
		}
	})

	t.Run("linux installed but inactive WARN", func(t *testing.T) {
		stateDir := t.TempDir()
		res := checkWireTapWith(ctx, wireTapEnv{
			goos:        "linux",
			now:         func() time.Time { return now },
			stateDir:    stateDir,
			lookPath:    func(string) (string, error) { return "/usr/local/bin/yeetd", nil },
			yeetdActive: func(context.Context) bool { return false },
			unitExists:  func() bool { return true },
		})
		if res.RawCode != StatusWarn || res.Remedy == "" {
			t.Fatalf("expected WARN with remedy, got %+v", res)
		}
	})

	t.Run("linux active but stale >24h WARN", func(t *testing.T) {
		stateDir := t.TempDir()
		wirePath := filepath.Join(stateDir, "wire-usage.jsonl")
		if err := os.WriteFile(wirePath, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		staleTime := now.Add(-25 * time.Hour)
		if err := os.Chtimes(wirePath, staleTime, staleTime); err != nil {
			t.Fatal(err)
		}
		res := checkWireTapWith(ctx, wireTapEnv{
			goos:        "linux",
			now:         func() time.Time { return now },
			stateDir:    stateDir,
			lookPath:    func(string) (string, error) { return "/usr/local/bin/yeetd", nil },
			yeetdActive: func(context.Context) bool { return true },
			unitExists:  func() bool { return true },
		})
		if res.RawCode != StatusWarn || !strings.Contains(res.Details, "> 24h") {
			t.Fatalf("expected WARN for stale file, got %+v", res)
		}
	})

	t.Run("yeetd active and user tap unit active passes; tap inactive warns", func(t *testing.T) {
		stateDir := t.TempDir()
		wirePath := filepath.Join(stateDir, "wire-usage.jsonl")
		if err := os.WriteFile(wirePath, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		res := checkWireTapWith(ctx, wireTapEnv{
			goos:        "linux",
			now:         func() time.Time { return now },
			stateDir:    stateDir,
			lookPath:    func(string) (string, error) { return "/usr/bin/yeetd", nil },
			yeetdActive: func(context.Context) bool { return true },
			tapActive:   func(context.Context) bool { return true },
			unitExists:  func() bool { return true },
		})
		if res.RawCode != StatusPass || !strings.Contains(res.Details, "tokenbadger-yeet-tap active") {
			t.Fatalf("expected PASS when yeetd + tap unit active, got %+v", res)
		}

		resWarn := checkWireTapWith(ctx, wireTapEnv{
			goos:        "linux",
			now:         func() time.Time { return now },
			stateDir:    stateDir,
			lookPath:    func(string) (string, error) { return "/usr/bin/yeetd", nil },
			yeetdActive: func(context.Context) bool { return true },
			tapActive:   func(context.Context) bool { return false },
			unitExists:  func() bool { return true },
		})
		if resWarn.RawCode != StatusWarn || !strings.Contains(resWarn.Details, "tokenbadger-yeet-tap.service inactive") {
			t.Fatalf("expected WARN when tap unit inactive, got %+v", resWarn)
		}
	})
}
