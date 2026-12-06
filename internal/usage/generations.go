package usage

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/mschulkind-oss/bedrock-spend/bridge"
	"github.com/mschulkind-oss/tokenbadger/internal/collector"
	config "github.com/mschulkind-oss/tokenbadger/internal/discovery"
	"io"
	"os"
	"path/filepath"
	"regexp"
)

func validateAccounting(path string) error {
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if e := config.SafePath(path+suffix, false); e != nil {
			return e
		}
	}
	return nil
}

type generation struct {
	Version   int    `json:"version"`
	Database  string `json:"database"`
	Inventory string `json:"inventory,omitempty"`
}

var generationName = regexp.MustCompile(`^usage-generation-[a-f0-9]{32}\.sqlite$`)

func readGeneration(path string) (generation, error) {
	var g generation
	if e := config.SafePath(path, false); e != nil {
		return g, e
	}
	f, e := os.Open(path)
	if e != nil {
		return g, e
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, 4097))
	if e != nil {
		return g, e
	}
	if len(b) > 4096 {
		return g, errors.New("generation manifest too large")
	}
	e = json.Unmarshal(b, &g)
	if e != nil {
		return g, e
	}
	if g.Version != 1 || !generationName.MatchString(g.Database) {
		return g, errors.New("invalid generation manifest")
	}
	return g, nil
}
func writeGeneration(path string, g generation) error {
	if e := config.SafePath(path, false); e != nil {
		return e
	}
	b, e := json.Marshal(g)
	if e != nil {
		return e
	}
	f, e := os.CreateTemp(filepath.Dir(path), ".generation-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if _, e = f.Write(b); e == nil {
		e = f.Sync()
	}
	if ce := f.Close(); e == nil {
		e = ce
	}
	if e != nil {
		return e
	}
	if e = os.Rename(f.Name(), path); e != nil {
		return e
	}
	dir, e := os.Open(filepath.Dir(path))
	if e != nil {
		return e
	}
	defer dir.Close()
	return dir.Sync()
}
func resolveGeneration(base string) (string, error) {
	g, e := readGeneration(filepath.Join(filepath.Dir(base), "usage-current.json"))
	if os.IsNotExist(e) {
		return base, nil
	}
	if e != nil {
		return "", e
	}
	target := filepath.Join(filepath.Dir(base), g.Database)
	if e = config.SafePath(target, false); e != nil {
		return "", e
	}
	if _, e = os.Stat(target); e != nil {
		return "", e
	}
	return target, nil
}

// Rebuild requires the shared application writer lock. Old generations and their sidecars are never removed.
func Rebuild(ctx context.Context, roots []collector.Root, o Options) (bridge.UpdateState, error) {
	snapshot := inventorySnapshot(roots, o)
	roots = snapshot.Roots
	if o.Inventory != nil {
		o.Inventory = func() collector.DiscoverySnapshot { return snapshot.Clone() }
	}
	if o.Database == "" {
		dir, e := config.DefaultState()
		if e != nil {
			return bridge.UpdateState{}, e
		}
		o.Database = filepath.Join(dir, "usage.sqlite")
	}
	var empty bridge.UpdateState
	for _, r := range roots {
		if r.Kind == collector.WorkspaceRegistration {
			resolved, err := filepath.EvalSymlinks(r.Workspace)
			if err != nil || resolved != filepath.Clean(r.Workspace) {
				return empty, errors.New("unsafe rebuild workspace")
			}
		}
	}
	active, e := ownedDatabase(roots, o)
	if e != nil {
		return empty, e
	}
	if filepath.Base(o.Database) != "usage.sqlite" {
		return empty, errors.New("rebuild requires resolved owned usage.sqlite location")
	}
	if _, e = os.Stat(active); e == nil {
		reader, err := openCached(ctx, active)
		if err != nil {
			return empty, err
		}
		reader.Close()
	} else if !os.IsNotExist(e) {
		return empty, e
	}
	if e = ctx.Err(); e != nil {
		return empty, e
	}
	dir := filepath.Dir(o.Database)
	if e = config.EnsureState(dir); e != nil {
		return empty, e
	}
	b, _ := json.Marshal(inventoryConfig(roots, o))
	sum := sha256.Sum256(b)
	inventory := hex.EncodeToString(sum[:])
	stagePath := filepath.Join(dir, "usage-stage.json")
	g, e := readGeneration(stagePath)
	if os.IsNotExist(e) {
		var id [16]byte
		if _, e = rand.Read(id[:]); e != nil {
			return empty, e
		}
		g = generation{Version: 1, Database: "usage-generation-" + hex.EncodeToString(id[:]) + ".sqlite", Inventory: inventory}
		if e = writeGeneration(stagePath, g); e != nil {
			return empty, e
		}
	} else if e != nil {
		return empty, e
	}
	stage := filepath.Join(dir, g.Database)
	if stage == active {
		// A crash after current-manifest publication can leave only this stale stage marker.
		// The active DB was recognized above; remove the marker, never the generation.
		if e = os.Remove(stagePath); e != nil {
			return empty, e
		}
		return Rebuild(ctx, roots, o)
	}
	if g.Inventory != inventory {
		if e = os.Remove(stagePath); e != nil {
			return empty, e
		}
		return Rebuild(ctx, roots, o)
	}
	if e = validateAccounting(stage); e != nil {
		return empty, e
	}
	if _, e = os.Stat(stage); e == nil {
		reader, err := openCached(ctx, stage)
		if err != nil {
			return empty, err
		}
		reader.Close()
	} else if !os.IsNotExist(e) {
		return empty, e
	}
	engine, e := bridge.Open(ctx, stage, bridge.Options{Workers: 2})
	if e != nil {
		return empty, e
	}
	var state bridge.UpdateState
	for {
		state, e = engine.Advance(ctx, inventoryConfig(roots, o), o.Batch)
		if o.OnProgress != nil {
			o.OnProgress(state)
		}
		if e != nil || state.Complete {
			break
		}
		if e = ctx.Err(); e != nil {
			break
		}
	}
	closeErr := engine.Close()
	if e != nil {
		return state, e
	}
	if closeErr != nil {
		return state, closeErr
	}
	if !state.Complete || state.Phase != "ready" {
		return state, errors.New("rebuild source coverage not successful")
	}
	if e = ctx.Err(); e != nil {
		return state, e
	}
	reader, e := openCached(ctx, stage)
	if e != nil {
		return state, e
	}
	verified, e := reader.CacheState(ctx)
	if e == nil {
		e = reader.VisitUsage(ctx, inventoryQuery(roots, o), func(bridge.UsageRow) error { return nil })
	}
	reader.Close()
	if e != nil || !verified.Complete || verified.Phase != "ready" {
		return state, errors.New("rebuild verification failed")
	}
	if e = ctx.Err(); e != nil {
		return state, e
	}
	if e = writeGeneration(filepath.Join(dir, "usage-current.json"), generation{Version: 1, Database: g.Database}); e != nil {
		return state, e
	}
	// Remove only the stage manifest, never accounting data or SQLite sidecars.
	if e = os.Remove(stagePath); e != nil {
		return state, e
	}
	return state, nil
}
