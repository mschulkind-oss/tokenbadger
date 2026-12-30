package backtest

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/mschulkind-oss/bedrock-spend/internal/spend"
)

func TestPreflightScopeMatchesExactTilde(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		t.Skip("no user home directory")
	}
	cleanHome := filepath.Clean(home)
	ev := spend.Event{
		SourceWorkspace: &cleanHome,
	}
	var s scope
	s.LocalScope.WorkspaceRoots = []string{"~"}
	if !preflightScopeMatches(ev, s) {
		t.Fatalf("expected preflightScopeMatches to match ~ for %q", cleanHome)
	}
}
