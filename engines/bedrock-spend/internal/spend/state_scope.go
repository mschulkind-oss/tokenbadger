package spend

import (
	"fmt"
	"path/filepath"
	"strings"
)

// Check only ancestor components, including canonical aliases. No recursive
// workspace traversal is needed to reject state beneath descendant producers.
func (e *Engine) validateStateScope(cfg SourceConfig) error {
	if e.database == "" || e.database == ":memory:" {
		return nil
	}
	state := canonical(filepath.Dir(e.database))
	for _, root := range cfg.WorkspaceRoots {
		root = canonical(root)
		if !within(state, []string{root}) {
			continue
		}
		rel, err := filepath.Rel(root, state)
		if err != nil {
			return err
		}
		parts := strings.Split(filepath.ToSlash(rel), "/")
		for i, part := range parts {
			if part == ".claude" || part == ".pi" || (part == ".yolo" && i+1 < len(parts) && (parts[i+1] == "home" || parts[i+1] == "agent-activity")) {
				return fmt.Errorf("accounting state overlaps a registered producer directory")
			}
		}
	}
	for _, roots := range cfg.NativeRoots {
		for _, root := range roots {
			if within(state, []string{canonical(root)}) {
				return fmt.Errorf("accounting state overlaps a registered history root")
			}
		}
	}
	return nil
}
