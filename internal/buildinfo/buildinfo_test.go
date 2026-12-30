package buildinfo

import (
	"runtime/debug"
	"strings"
	"testing"
)

// Version must always return a single-line, non-empty identity so telemetry and
// state records can carry it without a nil/empty guard.
func TestVersionIsWellFormed(t *testing.T) {
	v := Version()
	if v == "" {
		t.Fatal("Version returned empty string")
	}
	if strings.TrimSpace(v) != v {
		t.Fatalf("Version has surrounding whitespace: %q", v)
	}
	if strings.ContainsAny(v, "\n\r\t ") {
		t.Fatalf("Version must be a single token: %q", v)
	}
}

func TestReadAndInfoFrom(t *testing.T) {
	got := Read()
	if got.Go == "" {
		t.Fatal("Read().Go should be populated")
	}

	if zero := infoFrom(nil); zero != (Info{}) {
		t.Fatalf("infoFrom(nil) = %+v, want zero Info", zero)
	}

	bi := &debug.BuildInfo{
		GoVersion: "go1.24.1",
		Settings: []debug.BuildSetting{
			{Key: "vcs.revision", Value: "0123456789abcdef"},
			{Key: "vcs.time", Value: "2026-10-01T12:00:00Z"},
			{Key: "vcs.modified", Value: "true"},
		},
	}
	parsed := infoFrom(bi)
	if parsed.Go != "go1.24.1" || parsed.Revision != "0123456789abcdef" || parsed.Time != "2026-10-01T12:00:00Z" || !parsed.Modified {
		t.Fatalf("infoFrom(bi) = %+v", parsed)
	}
}

func TestInfoShortAndString(t *testing.T) {
	if got := (Info{}).Short(); got != unknown {
		t.Fatalf("empty Short() = %q, want %q", got, unknown)
	}
	if got := (Info{Revision: "abc123"}).Short(); got != "abc123" {
		t.Fatalf("short revision Short() = %q, want abc123", got)
	}
	if got := (Info{Revision: "0123456789abcdef"}).Short(); got != "0123456789ab" {
		t.Fatalf("long revision Short() = %q, want 0123456789ab", got)
	}

	noVCS := (Info{Go: "go1.24.1"}).String()
	if !strings.Contains(noVCS, "unknown revision") || !strings.Contains(noVCS, "go1.24.1") {
		t.Fatalf("no-VCS String() = %q", noVCS)
	}

	full := (Info{
		Revision: "0123456789abcdef",
		Time:     "2026-10-01T12:00:00Z",
		Modified: true,
		Go:       "go1.24.1",
	}).String()
	for _, want := range []string{"0123456789ab", "committed 2026-10-01T12:00:00Z", "modified checkout", "go1.24.1"} {
		if !strings.Contains(full, want) {
			t.Fatalf("full String() = %q, missing %q", full, want)
		}
	}
}
