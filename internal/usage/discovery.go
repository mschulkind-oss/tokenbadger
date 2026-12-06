package usage

import (
	"github.com/mschulkind-oss/bedrock-spend/bridge"
	"github.com/mschulkind-oss/tokenbadger/internal/collector"
)

func inventorySnapshot(roots []collector.Root, o Options) collector.DiscoverySnapshot {
	if o.Inventory != nil {
		return o.Inventory().Clone()
	}
	return collector.DiscoverySnapshot{Version: 1, Roots: append([]collector.Root(nil), roots...), Complete: true}
}
func inventoryConfig(roots []collector.Root, o Options) bridge.SourceConfig {
	s := inventorySnapshot(roots, o)
	c := WorkspaceConfig(s.Roots)
	c.NativeRoots = s.NativeRoots
	c.DiscoveryIncomplete = !s.Complete
	return c
}
func inventoryQuery(roots []collector.Root, o Options) bridge.UsageQuery {
	c := inventoryConfig(roots, o)
	return bridge.UsageQuery{From: o.From, To: o.To, WorkspaceRoots: c.WorkspaceRoots, NativeRoots: c.NativeRoots, ScopeRestricted: true}
}
func inventoryGuardRoots(roots []collector.Root, o Options) []collector.Root {
	s := inventorySnapshot(roots, o)
	out := append([]collector.Root(nil), s.Roots...)
	for _, paths := range s.NativeRoots {
		for _, path := range paths {
			out = append(out, collector.Root{Path: path, Kind: collector.ActivityRegistration})
		}
	}
	return out
}
