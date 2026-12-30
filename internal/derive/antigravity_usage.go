// Architecture and invariants: docs/reference/quota-usage-attribution.md

package derive

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/quota"
)

const (
	// AntigravityUsageSchemaVersion is the stable schema version for quota usage JSON output.
	AntigravityUsageSchemaVersion = 1

	evidenceGrainMetered   = "agy-brain-transcript"
	evidenceGrainUnmetered = "agy-brain-transcript-unmetered"
)

// AntigravityUsageOptions configures additive Antigravity quota usage attribution.
type AntigravityUsageOptions struct {
	Window string    // "current" (default) or "weekly"
	By     string    // "workspace", "model", "session", or "project"
	Since  time.Time // optional inclusive lower bound
	Until  time.Time // optional exclusive upper bound
}

// AntigravityUsageTokens holds summed metered token counts for a row, or all-null
// fields when a row has no metered segments.
type AntigravityUsageTokens struct {
	Input     *int64 `json:"input"`
	CacheRead *int64 `json:"cache_read"`
	Output    *int64 `json:"output"`
	Total     *int64 `json:"total"`
}

// AntigravityUsageRow represents one grouped attribution row with additive delta_percent.
type AntigravityUsageRow struct {
	Rank                   int                    `json:"rank"`
	Key                    *string                `json:"key"`
	Workspace              *string                `json:"workspace"`
	Project                *string                `json:"project"`
	Model                  *string                `json:"model"`
	ReasoningLevel         *string                `json:"reasoning_level"`
	Session                *string                `json:"session"`
	Tokens                 AntigravityUsageTokens `json:"tokens"`
	DeltaPercent           float64                `json:"delta_percent"`
	ShareOfConsumedPercent *float64               `json:"share_of_consumed_percent"`
	Segments               int                    `json:"segments"`
	UnmeteredSegments      int                    `json:"unmetered_segments"`
	FirstObservation       *time.Time             `json:"first_observation"`
	LastObservation        *time.Time             `json:"last_observation"`
	EvidenceGrain          string                 `json:"evidence_grain"`
}

// AntigravityUsageReport is the schema_version=1 additive quota usage report.
type AntigravityUsageReport struct {
	SchemaVersion                      int                   `json:"schema_version"`
	Plan                               string                `json:"plan"`
	Window                             string                `json:"window"`
	WindowMinutes                      *int                  `json:"window_minutes"`
	By                                 string                `json:"by"`
	Since                              *time.Time            `json:"since"`
	Until                              *time.Time            `json:"until"`
	ObservedDeltaPercent               float64               `json:"observed_delta_percent"`
	AttributedDeltaPercent             float64               `json:"attributed_delta_percent"`
	UnattributedDeltaPercent           float64               `json:"unattributed_delta_percent"`
	UnattributedShareOfConsumedPercent *float64              `json:"unattributed_share_of_consumed_percent"`
	ConsumptionEdges                   int                   `json:"consumption_edges"`
	UnattributedEdges                  int                   `json:"unattributed_edges"`
	EvidenceGrain                      *string               `json:"evidence_grain"`
	Rows                               []AntigravityUsageRow `json:"rows"`
	Notes                              []string              `json:"notes"`
}

type usageSegmentSlice struct {
	segIdx       int
	seg          local.AntigravitySegment
	hasTokens    bool
	metered      bool
	partIn       int64
	partCr       int64
	partOut      int64
	partTotal    int64
	deltaPercent float64
}

type usageGroupKey struct {
	key   string
	level string
}

type usageGroupAccum struct {
	gk                usageGroupKey
	keyPtr            *string
	segSeen           map[int]bool
	meteredSegments   int
	unmeteredSegments int
	in                int64
	cr                int64
	out               int64
	total             int64
	deltaPercent      float64
	firstObs          time.Time
	lastObs           time.Time
	workspaces        dimCollector
	projects          dimCollector
	models            dimCollector
	levels            dimCollector
	sessions          dimCollector
}

// dimCollector tracks whether all segments in a group share a single known value.
type dimCollector struct {
	initialized bool
	ambiguous   bool
	value       string
}

func (d *dimCollector) add(v string) {
	if d.ambiguous {
		return
	}
	if v == "" {
		d.ambiguous = true
		d.value = ""
		return
	}
	if !d.initialized {
		d.initialized = true
		d.value = v
		return
	}
	if d.value != v {
		d.ambiguous = true
		d.value = ""
	}
}

func (d *dimCollector) ptr() *string {
	if !d.initialized || d.ambiguous || d.value == "" {
		return nil
	}
	v := d.value
	return &v
}

// ComputeAntigravityUsage joins Antigravity quota consumption edges to brain-transcript
// segments and partitions each edge's DeltaPercent additively across matched segments.
func ComputeAntigravityUsage(edges []*quota.EdgeRecord, segments []local.AntigravitySegment, opts AntigravityUsageOptions) (*AntigravityUsageReport, error) {
	window := opts.Window
	if window == "" {
		window = "current"
	}
	if window != "current" && window != "weekly" {
		return nil, fmt.Errorf("invalid window %q: must be current or weekly", window)
	}
	switch opts.By {
	case "workspace", "model", "session", "project":
	default:
		return nil, fmt.Errorf("invalid by %q: must be workspace, model, session, or project", opts.By)
	}
	if !opts.Since.IsZero() && !opts.Until.IsZero() && !opts.Until.After(opts.Since) {
		return nil, fmt.Errorf("until (%s) must be after since (%s)", opts.Until.UTC().Format(time.RFC3339), opts.Since.UTC().Format(time.RFC3339))
	}

	seriesEdges, windowMinutes := selectAntigravityWindowSeries(edges, window)
	windowEdges, effSince, effUntil := selectAntigravityTimeWindow(seriesEdges, window, opts.Since, opts.Until)

	rep := &AntigravityUsageReport{
		SchemaVersion: AntigravityUsageSchemaVersion,
		Plan:          "antigravity",
		Window:        window,
		WindowMinutes: windowMinutes,
		By:            opts.By,
		Since:         effSince,
		Until:         effUntil,
		Rows:          make([]AntigravityUsageRow, 0),
		Notes:         make([]string, 0),
	}

	var burn []*quota.EdgeRecord
	for _, e := range windowEdges {
		if quota.EdgeCountsAsConsumption(e) {
			burn = append(burn, e)
			rep.ConsumptionEdges++
			rep.ObservedDeltaPercent += e.DeltaPercent
		}
	}

	if rep.ConsumptionEdges == 0 {
		rep.Notes = append(rep.Notes, "no consumption edges recorded in the selected window")
		return rep, nil
	}

	segments = dedupeAntigravitySegments(segments)
	edgesOf := matchAntigravitySegments(windowEdges, burn, segments)

	edgeSlices := make(map[*quota.EdgeRecord][]*usageSegmentSlice, len(burn))
	var allSlices []*usageSegmentSlice
	for i, seg := range segments {
		matched := edgesOf[i]
		if len(matched) == 0 {
			continue
		}
		slices := splitSegmentAcrossEdges(i, seg, matched)
		for idx, sl := range slices {
			edge := matched[idx]
			edgeSlices[edge] = append(edgeSlices[edge], sl)
			allSlices = append(allSlices, sl)
		}
	}

	multiModelSharedEdge := false
	for _, e := range burn {
		slices := edgeSlices[e]
		if len(slices) == 0 {
			rep.UnattributedDeltaPercent += e.DeltaPercent
			rep.UnattributedEdges++
			continue
		}
		var sumTok int64
		modelsOnEdge := make(map[string]struct{})
		for _, sl := range slices {
			if sl.hasTokens {
				sumTok += sl.partTotal
			}
			if m := knownDim(sl.seg.Model); m != "" {
				modelsOnEdge[m] = struct{}{}
			}
		}
		if len(modelsOnEdge) > 1 {
			multiModelSharedEdge = true
		}
		if sumTok > 0 {
			for _, sl := range slices {
				if sl.hasTokens && sl.partTotal > 0 {
					sl.deltaPercent = e.DeltaPercent * (float64(sl.partTotal) / float64(sumTok))
				} else {
					sl.deltaPercent = 0
				}
			}
		} else {
			share := e.DeltaPercent / float64(len(slices))
			for _, sl := range slices {
				sl.deltaPercent = share
			}
		}
	}

	groups := make(map[usageGroupKey]*usageGroupAccum)
	for _, sl := range allSlices {
		gk, keyPtr := groupKeyForSegment(sl.seg, opts.By)
		acc := groups[gk]
		if acc == nil {
			acc = &usageGroupAccum{
				gk:      gk,
				keyPtr:  keyPtr,
				segSeen: make(map[int]bool),
			}
			groups[gk] = acc
		}
		acc.deltaPercent += sl.deltaPercent
		if sl.hasTokens {
			acc.in += sl.partIn
			acc.cr += sl.partCr
			acc.out += sl.partOut
			acc.total += sl.partTotal
		}
		if !acc.segSeen[sl.segIdx] {
			acc.segSeen[sl.segIdx] = true
			if sl.metered {
				acc.meteredSegments++
			} else {
				acc.unmeteredSegments++
			}
			first, last := segmentSpan(sl.seg)
			if !first.IsZero() && (acc.firstObs.IsZero() || first.Before(acc.firstObs)) {
				acc.firstObs = first.UTC()
			}
			if !last.IsZero() && (acc.lastObs.IsZero() || last.After(acc.lastObs)) {
				acc.lastObs = last.UTC()
			}
			acc.workspaces.add(sl.seg.Workspace)
			acc.projects.add(knownDim(sl.seg.Repo))
			acc.models.add(knownDim(sl.seg.Model))
			acc.levels.add(sl.seg.ReasoningLevel)
			acc.sessions.add(sl.seg.Session)
		}
	}

	hasMeteredRow := false
	hasUnmeteredRow := false
	for _, acc := range groups {
		var tok AntigravityUsageTokens
		grain := evidenceGrainUnmetered
		if acc.meteredSegments > 0 {
			grain = evidenceGrainMetered
			hasMeteredRow = true
			inV, crV, outV, totV := acc.in, acc.cr, acc.out, acc.total
			tok = AntigravityUsageTokens{
				Input:     &inV,
				CacheRead: &crV,
				Output:    &outV,
				Total:     &totV,
			}
		} else {
			hasUnmeteredRow = true
		}

		var sharePtr *float64
		if rep.ObservedDeltaPercent > 0 {
			s := acc.deltaPercent / rep.ObservedDeltaPercent * 100
			sharePtr = &s
		}

		var firstPtr, lastPtr *time.Time
		if !acc.firstObs.IsZero() {
			t := acc.firstObs
			firstPtr = &t
		}
		if !acc.lastObs.IsZero() {
			t := acc.lastObs
			lastPtr = &t
		}

		row := AntigravityUsageRow{
			Key:                    acc.keyPtr,
			Workspace:              acc.workspaces.ptr(),
			Project:                acc.projects.ptr(),
			Model:                  acc.models.ptr(),
			ReasoningLevel:         acc.levels.ptr(),
			Session:                acc.sessions.ptr(),
			Tokens:                 tok,
			DeltaPercent:           acc.deltaPercent,
			ShareOfConsumedPercent: sharePtr,
			Segments:               len(acc.segSeen),
			UnmeteredSegments:      acc.unmeteredSegments,
			FirstObservation:       firstPtr,
			LastObservation:        lastPtr,
			EvidenceGrain:          grain,
		}
		rep.AttributedDeltaPercent += acc.deltaPercent
		rep.Rows = append(rep.Rows, row)
	}

	sortUsageRows(rep.Rows)
	for i := range rep.Rows {
		rep.Rows[i].Rank = i + 1
	}

	if rep.ObservedDeltaPercent > 0 {
		uShare := rep.UnattributedDeltaPercent / rep.ObservedDeltaPercent * 100
		rep.UnattributedShareOfConsumedPercent = &uShare
	}

	if hasMeteredRow {
		g := evidenceGrainMetered
		rep.EvidenceGrain = &g
	} else if hasUnmeteredRow {
		g := evidenceGrainUnmetered
		rep.EvidenceGrain = &g
	}

	if len(rep.Rows) == 0 {
		rep.Notes = append(rep.Notes, fmt.Sprintf("%d consumption edge(s) recorded in the selected window have no matching session evidence", rep.ConsumptionEdges))
	} else if rep.UnattributedEdges > 0 {
		rep.Notes = append(rep.Notes, fmt.Sprintf("%d of %d consumption edge(s) have no matching session evidence", rep.UnattributedEdges, rep.ConsumptionEdges))
	}
	if multiModelSharedEdge {
		rep.Notes = append(rep.Notes, "multiple models shared at least one consumption edge; edge delta_percent is partitioned proportionally by observed tokens")
	}

	return rep, nil
}

func selectAntigravityWindowSeries(edges []*quota.EdgeRecord, window string) ([]*quota.EdgeRecord, *int) {
	var agy []*quota.EdgeRecord
	for _, e := range edges {
		if e != nil && quota.NormalizePlanID(e.Plan) == "antigravity" {
			agy = append(agy, e)
		}
	}
	if len(agy) == 0 {
		return nil, nil
	}

	targetMinutes := 0
	if window == "weekly" {
		targetMinutes = 10080
	} else {
		has300 := false
		smallest := 0
		for _, e := range agy {
			if e.WindowMinutes == 300 {
				has300 = true
				break
			}
			if e.WindowMinutes > 0 && e.WindowMinutes != 10080 {
				if smallest == 0 || e.WindowMinutes < smallest {
					smallest = e.WindowMinutes
				}
			}
		}
		if has300 {
			targetMinutes = 300
		} else {
			targetMinutes = smallest
		}
	}
	if targetMinutes == 0 {
		return nil, nil
	}

	var poolEdges []*quota.EdgeRecord
	for _, e := range agy {
		if e.WindowMinutes == targetMinutes {
			poolEdges = append(poolEdges, e)
		}
	}
	if len(poolEdges) == 0 {
		return nil, nil
	}

	// Partition by (HeadlineWindowLabel, WindowGroup) so distinct Antigravity
	// pools sharing the same WindowMinutes (e.g. 300m "Gemini" vs "Claude & GPT OSS"
	// or two 10080m "Weekly" pools) are never pooled together.
	type poolKey struct {
		label string
		group string
	}
	pools := map[poolKey][]*quota.EdgeRecord{}
	var keys []poolKey
	for _, e := range poolEdges {
		k := poolKey{label: e.HeadlineWindowLabel, group: e.WindowGroup}
		if _, ok := pools[k]; !ok {
			keys = append(keys, k)
		}
		pools[k] = append(pools[k], e)
	}
	sort.Slice(keys, func(i, j int) bool {
		if window != "weekly" {
			gi, gj := keys[i].label == "Gemini", keys[j].label == "Gemini"
			if gi != gj {
				return gi
			}
		}
		if len(pools[keys[i]]) != len(pools[keys[j]]) {
			return len(pools[keys[i]]) > len(pools[keys[j]])
		}
		if keys[i].label != keys[j].label {
			return keys[i].label < keys[j].label
		}
		return keys[i].group < keys[j].group
	})
	out := pools[keys[0]]
	sort.SliceStable(out, func(i, j int) bool {
		return usageEdgeTime(out[i]).Before(usageEdgeTime(out[j]))
	})
	wm := targetMinutes
	return out, &wm
}

func selectAntigravityTimeWindow(series []*quota.EdgeRecord, window string, since, until time.Time) ([]*quota.EdgeRecord, *time.Time, *time.Time) {
	var effSince, effUntil *time.Time
	if !since.IsZero() {
		t := since.UTC()
		effSince = &t
	}
	if !until.IsZero() {
		t := until.UTC()
		effUntil = &t
	}

	if !since.IsZero() || !until.IsZero() {
		return quota.FilterEdgesByWindow(series, since, until), effSince, effUntil
	}
	if len(series) == 0 {
		return nil, nil, nil
	}

	// Automatic active window: strictly after latest IsReset || WindowRoll || WindowSwitch (excluding GapRecovery).
	boundaryIdx := -1
	for i := len(series) - 1; i >= 0; i-- {
		e := series[i]
		if e.IsReset || e.WindowRoll || e.WindowSwitch {
			boundaryIdx = i
			break
		}
	}

	if boundaryIdx >= 0 {
		boundaryTime := usageEdgeTime(series[boundaryIdx])
		s := boundaryTime.Add(time.Nanosecond).UTC()
		effSince = &s
		var out []*quota.EdgeRecord
		for _, e := range series {
			if usageEdgeTime(e).After(boundaryTime) {
				out = append(out, e)
			}
		}
		if len(out) > 0 {
			u := usageEdgeTime(out[len(out)-1]).Add(time.Nanosecond).UTC()
			effUntil = &u
		}
		return out, effSince, effUntil
	}

	span := 5 * time.Hour
	if window == "weekly" {
		span = 168 * time.Hour
	}
	lastTime := usageEdgeTime(series[len(series)-1])
	cutoff := lastTime.Add(-span)
	s := cutoff.UTC()
	u := lastTime.Add(time.Nanosecond).UTC()
	effSince = &s
	effUntil = &u

	var out []*quota.EdgeRecord
	for _, e := range series {
		if !usageEdgeTime(e).Before(cutoff) {
			out = append(out, e)
		}
	}
	return out, effSince, effUntil
}

func usageEdgeTime(e *quota.EdgeRecord) time.Time {
	if !e.EndTime.IsZero() {
		return e.EndTime
	}
	return e.StartTime
}

func splitSegmentAcrossEdges(segIdx int, seg local.AntigravitySegment, matched []*quota.EdgeRecord) []*usageSegmentSlice {
	hasTokens := seg.Input != nil || seg.CacheRead != nil || seg.Output != nil
	metered := hasTokens
	inVal, crVal, outVal, total := segmentTokenTotals(seg)

	slices := make([]*usageSegmentSlice, len(matched))
	if !hasTokens || len(matched) == 1 {
		for idx := range matched {
			sl := &usageSegmentSlice{
				segIdx:    segIdx,
				seg:       seg,
				hasTokens: hasTokens,
				metered:   metered,
			}
			if hasTokens && idx == 0 {
				sl.partIn = inVal
				sl.partCr = crVal
				sl.partOut = outVal
				sl.partTotal = total
			}
			slices[idx] = sl
		}
		return slices
	}

	sumDelta := 0.0
	for _, e := range matched {
		sumDelta += e.DeltaPercent
	}
	var priorIn, priorCr, priorOut int64
	for idx, e := range matched {
		var pIn, pCr, pOut int64
		if idx == len(matched)-1 {
			pIn = inVal - priorIn
			pCr = crVal - priorCr
			pOut = outVal - priorOut
		} else {
			share := 1.0 / float64(len(matched))
			if sumDelta > 0 {
				share = e.DeltaPercent / sumDelta
			}
			pIn = int64(float64(inVal) * share)
			pCr = int64(float64(crVal) * share)
			pOut = int64(float64(outVal) * share)
			priorIn += pIn
			priorCr += pCr
			priorOut += pOut
		}
		slices[idx] = &usageSegmentSlice{
			segIdx:    segIdx,
			seg:       seg,
			hasTokens: true,
			metered:   metered,
			partIn:    pIn,
			partCr:    pCr,
			partOut:   pOut,
			partTotal: pIn + pCr + pOut,
		}
	}
	return slices
}

func groupKeyForSegment(seg local.AntigravitySegment, by string) (usageGroupKey, *string) {
	switch by {
	case "workspace":
		return usageGroupKey{key: seg.Workspace}, ptrIfNonEmpty(seg.Workspace)
	case "project":
		k := knownDim(seg.Repo)
		return usageGroupKey{key: k}, ptrIfNonEmpty(k)
	case "model":
		k := knownDim(seg.Model)
		return usageGroupKey{key: k, level: seg.ReasoningLevel}, ptrIfNonEmpty(k)
	case "session":
		return usageGroupKey{key: seg.Session}, ptrIfNonEmpty(seg.Session)
	default:
		return usageGroupKey{}, nil
	}
}

func knownDim(v string) string {
	if v == "" || v == "unknown" {
		return ""
	}
	return v
}

func ptrIfNonEmpty(v string) *string {
	if v == "" {
		return nil
	}
	s := v
	return &s
}

func segmentSpan(seg local.AntigravitySegment) (time.Time, time.Time) {
	first, last := seg.First, seg.Last
	if first.IsZero() {
		first = last
	}
	if last.IsZero() {
		last = first
	}
	return first, last
}

func sortUsageRows(rows []AntigravityUsageRow) {
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a.DeltaPercent != b.DeltaPercent {
			return a.DeltaPercent > b.DeltaPercent
		}
		if (a.Tokens.Total != nil) != (b.Tokens.Total != nil) {
			return a.Tokens.Total != nil
		}
		if a.Tokens.Total != nil && *a.Tokens.Total != *b.Tokens.Total {
			return *a.Tokens.Total > *b.Tokens.Total
		}
		if (a.Key != nil) != (b.Key != nil) {
			return a.Key != nil
		}
		if a.Key != nil && *a.Key != *b.Key {
			return *a.Key < *b.Key
		}
		if (a.ReasoningLevel != nil) != (b.ReasoningLevel != nil) {
			return a.ReasoningLevel != nil
		}
		if a.ReasoningLevel != nil && *a.ReasoningLevel != *b.ReasoningLevel {
			return *a.ReasoningLevel < *b.ReasoningLevel
		}
		return false
	})
}

// RenderAntigravityUsageText prints a human-readable summary table for AntigravityUsageReport.
func RenderAntigravityUsageText(w io.Writer, rep *AntigravityUsageReport) {
	if rep == nil {
		return
	}
	fmt.Fprintf(w, "=== ANTIGRAVITY QUOTA USAGE (%s) ===\n", strings.ToUpper(rep.By))
	windowStr := rep.Window
	if rep.WindowMinutes != nil {
		windowStr = fmt.Sprintf("%s (%dm)", rep.Window, *rep.WindowMinutes)
	}
	fmt.Fprintf(w, "Plan:         %s\n", rep.Plan)
	fmt.Fprintf(w, "Window:       %s\n", windowStr)
	if rep.Since != nil || rep.Until != nil {
		sinceStr, untilStr := "-", "-"
		if rep.Since != nil {
			sinceStr = rep.Since.UTC().Format(time.RFC3339)
		}
		if rep.Until != nil {
			untilStr = rep.Until.UTC().Format(time.RFC3339)
		}
		fmt.Fprintf(w, "Bounds:       [%s, %s)\n", sinceStr, untilStr)
	}
	fmt.Fprintf(w, "Observed:     %.1f%% (%d consumption edge(s))\n", rep.ObservedDeltaPercent, rep.ConsumptionEdges)
	fmt.Fprintf(w, "Attributed:   %.1f%%\n", rep.AttributedDeltaPercent)
	unattrShare := "-"
	if rep.UnattributedShareOfConsumedPercent != nil {
		unattrShare = fmt.Sprintf("%.1f%%", *rep.UnattributedShareOfConsumedPercent)
	}
	fmt.Fprintf(w, "Unattributed: %.1f%% (%s, %d edge(s))\n", rep.UnattributedDeltaPercent, unattrShare, rep.UnattributedEdges)
	if rep.EvidenceGrain != nil {
		fmt.Fprintf(w, "Evidence:     %s\n", *rep.EvidenceGrain)
	}

	if len(rep.Rows) > 0 {
		fmt.Fprintf(w, "------------------------------------------\n")
		fmt.Fprintf(w, "%-4s %-36s %-8s %8s %8s %10s %5s %s\n", "RANK", "KEY", "LEVEL", "DELTA%", "SHARE%", "TOKENS", "SEGS", "GRAIN")
		for _, r := range rep.Rows {
			key := "<null>"
			if r.Key != nil {
				key = *r.Key
			}
			level := "-"
			if r.ReasoningLevel != nil {
				level = *r.ReasoningLevel
			}
			share := "-"
			if r.ShareOfConsumedPercent != nil {
				share = fmt.Sprintf("%.1f%%", *r.ShareOfConsumedPercent)
			}
			tok := "-"
			if r.Tokens.Total != nil {
				tok = FormatBigNumber(*r.Tokens.Total)
			}
			fmt.Fprintf(w, "%-4d %-36s %-8s %7.1f%% %8s %10s %5d %s\n", r.Rank, key, level, r.DeltaPercent, share, tok, r.Segments, r.EvidenceGrain)
		}
	}

	for _, n := range rep.Notes {
		fmt.Fprintf(w, "note: %s\n", n)
	}
}
