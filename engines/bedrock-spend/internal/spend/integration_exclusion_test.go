package spend

import (
	"os"
	"path/filepath"
	"testing"
)

func TestIntegrationExcludedSymlinkIsNotReadFailure(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 1)
	if err := os.Symlink(t.TempDir(), filepath.Join(repo, "excluded")); err != nil {
		t.Fatal(err)
	}
	s, err := e.Advance(testContext, cfg, AdvanceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if s.Phase == "failed" || !s.Complete {
		t.Fatal("authorized exclusions reported as failed source", s)
	}
	found := false
	for _, d := range s.Diagnostics {
		if d.Code == "symlink-outside-root" {
			found = true
		}
	}
	if !found {
		t.Fatal("exclusion hidden")
	}
}
