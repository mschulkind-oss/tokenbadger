package buildinfo

import (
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
