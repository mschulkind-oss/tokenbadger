package usage

import (
	"context"
	"github.com/mschulkind-oss/bedrock-spend/bridge"
	"github.com/mschulkind-oss/tokenbadger/internal/collector"
)

func CacheStatus(ctx context.Context, roots []collector.Root, o Options) (bridge.UpdateState, error) {
	inventory := inventorySnapshot(roots, o)
	roots = inventory.Roots
	if o.Inventory != nil {
		o.Inventory = func() collector.DiscoverySnapshot { return inventory.Clone() }
	}
	path, e := ownedDatabase(roots, o)
	if e != nil {
		return bridge.UpdateState{}, e
	}
	engine, e := openCached(ctx, path)
	if e != nil {
		return bridge.UpdateState{}, e
	}
	defer engine.Close()
	state, err := engine.CacheState(ctx)
	if err != nil {
		return state, err
	}
	if !inventory.Complete {
		state.Complete = false
		state.Diagnostics = append(state.Diagnostics, bridge.Diagnostic{Code: "discovery-incomplete", Count: 1})
	}
	for _, d := range inventory.Diagnostics {
		state.Diagnostics = append(state.Diagnostics, bridge.Diagnostic{Code: d.Code, Count: int64(d.Count)})
	}
	return state, nil
}
