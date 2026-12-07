package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/mschulkind-oss/tokenbadger/internal/config"
	"github.com/mschulkind-oss/tokenbadger/internal/derive"
	"github.com/mschulkind-oss/tokenbadger/internal/quota"
)

// edgeAttributionPathResolver is the single seam that resolves the derived edge
// attribution artifact path, shared by the 'quota backfill' writer and every
// edges API reader (the web handler and the delta hub). It is
// config.ResolveEdgeAttributionPath; declared as a variable only so the
// shared-resolution test can observe that both callers route through it.
// Production never reassigns it.
var edgeAttributionPathResolver = config.ResolveEdgeAttributionPath

// resolveEdgeAttributionPath is the one path resolution for the derived edge
// attribution artifact. An explicit value (--out, or a caller-provided path)
// wins; otherwise the shared resolver supplies the default. Neither the backfill
// writer nor an API reader computes the default itself, so the artifact is
// always written and read at one path instead of drifting apart.
func resolveEdgeAttributionPath(explicit string, cfg *config.UserConfig, dbDir string) string {
	if e := strings.TrimSpace(explicit); e != "" {
		return e
	}
	return edgeAttributionPathResolver(cfg, dbDir)
}

// edgeAttributionWritePath is the artifact path 'quota backfill' writes: an
// explicit --out wins, otherwise the same default the edges API reads. It is the
// writer's single call site for resolveEdgeAttributionPath.
func edgeAttributionWritePath(explicitOut string, cfg *config.UserConfig, dbDir string) string {
	return resolveEdgeAttributionPath(explicitOut, cfg, dbDir)
}

// edgeAttributionReadPath is the artifact path every edges API reader reads: the
// same resolution the backfill writer uses. It is the reader's single call site
// for resolveEdgeAttributionPath.
func edgeAttributionReadPath(cfg *config.UserConfig, dbDir string) string {
	return resolveEdgeAttributionPath("", cfg, dbDir)
}

// sameFilePath reports whether a and b name the same file, comparing cleaned
// absolute paths so a relative --out cannot alias the absolute edge log.
func sameFilePath(a, b string) bool {
	ap, errA := filepath.Abs(a)
	bp, errB := filepath.Abs(b)
	if errA != nil || errB != nil {
		return a == b
	}
	return filepath.Clean(ap) == filepath.Clean(bp)
}

// Provenance labels carried on each edge in GET /api/v1/quota/edges. Observed
// values are measured at capture time and recorded in the append-only edge log;
// reconstructed values are re-derived after the fact from session transcripts
// by 'quota backfill'. They are never conflated.
const (
	provenanceObserved      = "observed"
	provenanceReconstructed = "reconstructed"
	provenanceNone          = "none"
)

// EdgeAttribution is a token/model attribution view. It carries the
// reconstructed (backfilled) attribution in its own field on EdgeResponseItem
// so a re-derived value can never overwrite the observed fields.
type EdgeAttribution struct {
	TotalTokens   int64                           `json:"total_tokens"`
	TotalListCost float64                         `json:"total_list_cost"`
	Models        map[string]quota.EdgeModelStats `json:"models,omitempty"`
}

// edgeAttributionLookup is the read-time join of the derived backfill artifact:
// edge_id -> derived attribution, plus a non-empty warning when a configured
// artifact exists but could not be used. A nil entries map means no artifact,
// which is the normal un-backfilled state.
type edgeAttributionLookup struct {
	entries map[string]backfillArtifactEntry
	warning string
}

// loadEdgeAttributionLookup reads the derived edge attribution artifact at path
// (the file 'quota backfill --out' emits). An empty path or a missing file
// yields an empty lookup and no warning: no artifact is the normal state. A
// present but unreadable or malformed artifact yields an empty lookup and a
// warning so the caller can surface it without crashing or inventing zeros.
func loadEdgeAttributionLookup(path string) edgeAttributionLookup {
	if strings.TrimSpace(path) == "" {
		return edgeAttributionLookup{}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if envDurable := os.Getenv("YOLO_DURABLE_DIR"); envDurable != "" {
				dp := filepath.Join(envDurable, config.DefaultEdgeAttributionFile)
				if dData, dErr := os.ReadFile(dp); dErr == nil {
					var art backfillArtifact
					if err := json.Unmarshal(dData, &art); err == nil && art.Edges != nil {
						return edgeAttributionLookup{entries: art.Edges}
					}
				}
			}
			fallback := filepath.Join(".yolo", "durable", config.DefaultEdgeAttributionFile)
			if dData, dErr := os.ReadFile(fallback); dErr == nil {
				var art backfillArtifact
				if err := json.Unmarshal(dData, &art); err == nil && art.Edges != nil {
					return edgeAttributionLookup{entries: art.Edges}
				}
			}
			return edgeAttributionLookup{}
		}
		return edgeAttributionLookup{warning: fmt.Sprintf("edge attribution artifact %s could not be read: %v", path, err)}
	}
	var art backfillArtifact
	if err := json.Unmarshal(data, &art); err != nil {
		return edgeAttributionLookup{warning: fmt.Sprintf("edge attribution artifact %s is malformed: %v", path, err)}
	}
	if art.Edges == nil {
		return edgeAttributionLookup{warning: fmt.Sprintf("edge attribution artifact %s has no edges map; reconstructed provenance unavailable", path)}
	}
	return edgeAttributionLookup{entries: art.Edges}
}

// attachReconstructedAttribution joins backfilled token and model data onto
// edges that were recorded with empty or zero tokens, leaving measured
// edges untouched.
func attachReconstructedAttribution(edges []*quota.EdgeRecord, lookup edgeAttributionLookup) {
	if len(lookup.entries) == 0 {
		return
	}
	for _, e := range edges {
		if e == nil {
			continue
		}
		if (e.Tokens == nil || e.Tokens.Total <= 0) && len(e.Models) == 0 {
			key := derive.EdgeBackfillKey(e)
			if entry, ok := lookup.entries[key]; ok && entry.Tokens != nil && entry.Tokens.Total > 0 {
				e.Tokens = entry.Tokens
				e.Models = entry.Models
			}
		}
	}
}

// applyReconstructed attaches the derived attribution for e to item. The
// artifact is keyed by the same stable edge key the backfill writer used
// (quota.EdgeBackfillKey). Observed values, already set from the edge log, are
// never overwritten: reconstructed evidence lives in its own field, and
// provenance only becomes "reconstructed" when the edge log recorded no
// measured tokens. An artifact entry with no positive total adds nothing, so an
// edge with no evidence stays empty rather than rendering a fabricated zero.
func applyReconstructed(item *EdgeResponseItem, e *quota.EdgeRecord, attr edgeAttributionLookup) {
	if len(attr.entries) == 0 {
		return
	}
	entry, ok := attr.entries[derive.EdgeBackfillKey(e)]
	if !ok || entry.Tokens == nil || entry.Tokens.Total <= 0 {
		return
	}
	item.Reconstructed = &EdgeAttribution{
		TotalTokens:   entry.Tokens.Total,
		TotalListCost: entry.Tokens.ListCost,
		Models:        entry.Models,
	}
	if item.Provenance != provenanceObserved {
		item.Provenance = provenanceReconstructed
	}
}
