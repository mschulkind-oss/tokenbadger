package spend

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRepairDiscardDiagnosticAtCheckpoint(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a.jsonl")
	if err := os.WriteFile(p, []byte(strings.Repeat("x", 20000)), 0600); err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(p)
	s := source{Path: p, Agent: "pi", Meta: metadataOf(st)}
	r := parseSource(testContext, parseJob{Source: s, Limits: AdvanceOptions{MaxBytes: 4096, MaxLines: 1}})
	found := false
	for _, d := range r.Diagnostics {
		if d.Code == "oversized-line" {
			found = true
		}
	}
	if !found {
		t.Fatal("committed source-loss checkpoint had no diagnostic")
	}
	s.Agent = "cloud-usage-v2"
	m := parseMetadataSource(testContext, parseJob{Source: s, Limits: AdvanceOptions{MaxBytes: 4096, MaxLines: 1}})
	found = false
	for _, d := range m.Diagnostics {
		if d.Code == "claude-metadata-invalid-record" {
			found = true
		}
	}
	if !found {
		t.Fatal("committed metadata-loss checkpoint had no diagnostic")
	}
}
