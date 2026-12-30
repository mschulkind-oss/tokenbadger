package quota

import (
	"strings"
	"time"
)

// Read-side plan-identity normalization.
//
// The muse subscription was written under two plan ids: the registered
// `metamuse-coder` (no successful telemetry after 2026-10-16T01:51:44Z) and
// upstream's `muse-code` (fresh from 2026-10-16T01:52:14Z); a legacy `muse` id
// also appears in older history. The durable logs record that split verbatim
// and are never rewritten, so every read path normalizes plan ids to the
// registered id and resolves same-instant collisions deterministically. That
// makes the history one continuous series, with no duplicate plan entry and no
// double counting.
//
// Tie-break (total and independent of file/scan order): when two rows for the
// same canonical plan share an instant, the already-registered id wins; if
// neither id is registered (two aliases), the lexicographically smaller
// original id wins.

// NormalizePlanID maps every known plan alias/vendor spelling to its
// registered plan ID: openai -> openai-codex, anthropic -> anthropic-claude,
// and metamuse/muse/muse-code -> metamuse-coder. Unknown ids (including "")
// pass through unchanged so dynamic plans keep working.
func NormalizePlanID(id string) string {
	switch strings.ToLower(id) {
	case "openai":
		return "openai-codex"
	case "anthropic":
		return "anthropic-claude"
	case "metamuse", "muse", "muse-code":
		return "metamuse-coder"
	default:
		return id
	}
}

// preferPlanID returns the id to keep when two rows for the same canonical plan
// collide at one instant: the registered id (unchanged by NormalizePlanID),
// else the lexicographically smaller id. Ties return a, so a genuine duplicate
// (a == b) keeps the first-seen row.
func preferPlanID(a, b string) string {
	aCanon := a == NormalizePlanID(a)
	bCanon := b == NormalizePlanID(b)
	switch {
	case aCanon && !bCanon:
		return a
	case bCanon && !aCanon:
		return b
	}
	if a <= b {
		return a
	}
	return b
}

// CanonicalSnapshotMap collapses a plan-id-keyed snapshot map onto registered
// plan IDs, keeping the newest snapshot per plan. Same-instant collisions
// resolve via preferPlanID. A snapshot whose id is an alias is copied with its
// Plan field rewritten to the registered id, so no consumer reads a stale
// alias; a snapshot already keyed by its registered id is returned as-is.
func CanonicalSnapshotMap(in map[string]*QuotaSnapshot) map[string]*QuotaSnapshot {
	out := make(map[string]*QuotaSnapshot, len(in))
	kept := make(map[string]string, len(in))
	for id, snap := range in {
		if snap == nil {
			continue
		}
		canon := NormalizePlanID(id)
		prev, ok := out[canon]
		if ok && !snapshotPreferred(snap, id, prev, kept[canon]) {
			continue
		}
		out[canon] = canonicalSnapshotCopy(snap, canon)
		kept[canon] = id
	}
	return out
}

// snapshotPreferred reports whether candidate (idC) beats incumbent (idI) for
// one canonical plan: the newer timestamp wins, and a same-instant tie resolves
// by preferPlanID.
func snapshotPreferred(c *QuotaSnapshot, idC string, i *QuotaSnapshot, idI string) bool {
	if !c.Timestamp.Equal(i.Timestamp) {
		return c.Timestamp.After(i.Timestamp)
	}
	return preferPlanID(idC, idI) == idC
}

// canonicalSnapshotCopy returns snap unchanged when it already carries its
// registered id, otherwise a shallow copy with Plan rewritten so callers never
// see an alias (the input snapshot is never mutated).
func canonicalSnapshotCopy(snap *QuotaSnapshot, canon string) *QuotaSnapshot {
	if snap.Plan == canon {
		return snap
	}
	cp := *snap
	cp.Plan = canon
	return &cp
}

// canonicalizeEdgePlan rewrites each edge's Plan to its registered id and drops
// same-instant duplicates of one canonical plan, keeping the preferred row
// (registered id over alias, then lexicographic). Edges arrive oldest-first.
func canonicalizeEdgePlan(edges []*EdgeRecord) []*EdgeRecord {
	out := make([]*EdgeRecord, 0, len(edges))
	idxByKey := make(map[string]int, len(edges))
	keptOrig := make(map[string]string, len(edges))
	for _, e := range edges {
		if e == nil {
			continue
		}
		orig := e.Plan
		canon := NormalizePlanID(orig)
		key := canon + "\x00" + e.EndTime.UTC().Format(time.RFC3339Nano)
		if e.WindowSeries {
			key += "\x00series\x00" + windowSeriesKey(e.WindowGroup, e.HeadlineWindowLabel, e.WindowMinutes)
		} else {
			key += "\x00headline"
		}
		if i, ok := idxByKey[key]; ok {
			if orig != keptOrig[key] && preferPlanID(orig, keptOrig[key]) == orig {
				e.Plan = canon
				out[i] = e
				keptOrig[key] = orig
			}
			continue
		}
		e.Plan = canon
		idxByKey[key] = len(out)
		keptOrig[key] = orig
		out = append(out, e)
	}
	return out
}
