package discovery

import (
	"errors"
	"path/filepath"

	"github.com/mschulkind-oss/tokenbadger/internal/collector"
)

// ValidateDiscoveryState checks configured placement without creating state or
// reading a registry. Call it before acquiring a lock that can create state.
func (p Profile) ValidateDiscoveryState() error {
	return p.validateDiscoveryState(false)
}

// ValidateDiscoveryStateCached checks placement with lexical comparisons only;
// no producer stat or filesystem alias resolution is permitted in cached reads.
// SafePath still validates the separate owned state location.
func (p Profile) ValidateDiscoveryStateCached() error {
	return p.validateDiscoveryState(true)
}

func (p Profile) validateDiscoveryState(cached bool) error {
	collections, native, err := p.discoveryPaths()
	if err != nil {
		return err
	}
	roots := []collector.Root{}
	if len(p.Workspaces)+len(p.SourceRoots) > 0 {
		roots, err = collector.Register(p.Workspaces, p.SourceRoots, "", "")
		if err != nil {
			return err
		}
	}
	for _, path := range collections {
		roots = append(roots, collector.Root{Workspace: path, Path: filepath.Join(path, collector.RelativeRoot), Kind: collector.WorkspaceRegistration})
	}
	for _, paths := range native {
		for _, path := range paths {
			roots = append(roots, collector.Root{Path: path, Kind: collector.ActivityRegistration})
		}
	}
	overlap := StateOverlapsSourcesCached
	if !cached {
		overlap = StateOverlapsSources
	}
	if overlap(roots, p.StateDir) {
		return errors.New("stateDir overlaps discovery sources")
	}
	return SafePath(p.StateDir, true)
}
