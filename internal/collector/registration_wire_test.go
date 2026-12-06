package collector

import (
	"path/filepath"
	"testing"
)

func TestRegistrationRejectsPathsOutsideSafePublicWireText(t *testing.T) {
	cwd := t.TempDir()
	for _, suffix := range []string{"repo\nname", "repo\tname", "repo\x7fname", "repo\x01name"} {
		path := filepath.Join(cwd, suffix)
		for _, exact := range []bool{false, true} {
			var workspaces, sources []string
			if exact {
				sources = []string{path}
			} else {
				workspaces = []string{path}
			}
			if _, err := Register(workspaces, sources, cwd, ""); err == nil {
				t.Errorf("unsafe registered path accepted: %q, exact=%v", path, exact)
			}
		}
		if _, err := Register(nil, nil, cwd, path); err == nil {
			t.Errorf("unsafe environment source accepted: %q", path)
		}
	}
	if _, err := Register([]string{filepath.Join(cwd, "unicode-α-space name")}, nil, cwd, ""); err != nil {
		t.Fatalf("safe Unicode/space path rejected: %v", err)
	}
}
