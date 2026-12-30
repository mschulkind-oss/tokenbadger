package derive

import (
	"fmt"
	"io"
	"sort"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/quota"
)

// antigravityLabelModels is the OPERATOR-SUPPLIED mapping from a native
// antigravity window label to the models that pool into it. It is not a
// measured fact: the telemetry labels windows by pool name, and nothing in the
// recorded data ties a label to a model. Treat it as a reporting hint, and
// keep the per-model and per-label totals separate so a wrong mapping cannot
// corrupt the measured numbers.
//
//	"Gemini"           -> Gemini 3.8 Flash + Gemini 4 Hydrogen + Gemini 4 Argon (unified pool)
//	"Claude & GPT OSS" -> unused models
//	"Weekly"           -> historical pre-unification Gemini 4 Argon pool
var antigravityLabelModels = map[string][]string{
	"Gemini":           {"Gemini 3.8 Flash", "Gemini 4 Hydrogen", "Gemini 4 Argon"},
	"Claude & GPT OSS": {},
	"Weekly":           {"Gemini 4 Argon"},
}

// AntigravityModelAttribution is one model's (and reasoning level's) share of
// the tokens attributed to antigravity quota edges.
type AntigravityModelAttribution struct {
	Model            string  `json:"model"`
	ReasoningLevel   string  `json:"reasoning_level,omitempty"`
	Sessions         int     `json:"sessions"`
	Segments         int     `json:"segments"`
	Input            int64   `json:"input"`
	CacheRead        int64   `json:"cache_read"`
	Output           int64   `json:"output"`
	Total            int64   `json:"total"`
	Edges            int     `json:"edges"`
	DeltaPercent     float64 `json:"delta_percent"`
	TokensPerPercent float64 `json:"tokens_per_percent"`
	PercentPerMtok   float64 `json:"percent_per_mtok"`
}

// AntigravityLabelAttribution is one telemetry window label's share: the
// percent the recorded edges burned in that window and the tokens attributed
// to them. Models lists the operator-supplied pool membership, never a
// measured join.
type AntigravityLabelAttribution struct {
	Label             string   `json:"label"`
	WindowMinutes     int      `json:"window_minutes"`
	Models            []string `json:"models,omitempty"`
	Edges             int      `json:"edges"`
	UnattributedEdges int      `json:"unattributed_edges,omitempty"`
	DeltaPercent      float64  `json:"delta_percent"`
	AttributedTokens  int64    `json:"attributed_tokens"`
	TokensPerPercent  float64  `json:"tokens_per_percent"`
	PercentPerMtok    float64  `json:"percent_per_mtok"`
	NoSessionEvidence bool     `json:"no_session_evidence,omitempty"`
}

// AntigravityProjectModelAttribution is one project+model's share of
// attributed AGY tokens and quota edges.
type AntigravityProjectModelAttribution struct {
	Repo             string  `json:"repo"`
	Model            string  `json:"model"`
	ReasoningLevel   string  `json:"reasoning_level,omitempty"`
	Segments         int     `json:"segments"`
	Sessions         int     `json:"sessions"`
	Edges            int     `json:"edges"`
	DeltaPercent     float64 `json:"delta_percent"`
	Input            int64   `json:"input"`
	CacheRead        int64   `json:"cache_read"`
	Output           int64   `json:"output"`
	Total            int64   `json:"total"`
	SharePercent     float64 `json:"share_percent"`
	TokensPerPercent float64 `json:"tokens_per_percent"`
	PercentPerMtok   float64 `json:"percent_per_mtok"`
}

// AntigravityAttribution is the antigravity correlate report: recorded quota
// edges joined to AGY brain-transcript model segments by time window.
type AntigravityAttribution struct {
	Plan                 string                               `json:"plan"`
	ResetsAt             *time.Time                           `json:"resets_at,omitempty"`
	Edges                int                                  `json:"edges"`
	ConsumptionEdges     int                                  `json:"consumption_edges"`
	UnattributedEdges    int                                  `json:"unattributed_edges,omitempty"`
	NoSessionEvidence    bool                                 `json:"no_session_evidence,omitempty"`
	TotalDeltaPercent    float64                              `json:"total_delta_percent"`
	AttributedTokens     int64                                `json:"attributed_tokens"`
	UnattributedTokens   int64                                `json:"unattributed_tokens"`
	UnattributedSegments int                                  `json:"unattributed_segments"`
	Segments             int                                  `json:"segments"`
	Models               []AntigravityModelAttribution        `json:"models"`
	ProjectModels        []AntigravityProjectModelAttribution `json:"project_models,omitempty"`
	Labels               []AntigravityLabelAttribution        `json:"labels"`
	Notes                []string                             `json:"notes"`
}

// AntigravityWindowedAttribution holds per-window Antigravity attribution
// reports partitioned by resets_at so edges are never pooled across resets.
type AntigravityWindowedAttribution struct {
	Plan                 string                    `json:"plan"`
	Windows              []*AntigravityAttribution `json:"windows"`
	UnattributedTokens   int64                     `json:"unattributed_tokens"`
	UnattributedSegments int                       `json:"unattributed_segments"`
	Notes                []string                  `json:"notes,omitempty"`
}

type antigravityWindowContribution struct {
	seg     local.AntigravitySegment
	in      int64
	cr      int64
	out     int64
	total   int64
	matched []*quota.EdgeRecord
}

// AttributeAntigravity joins antigravity quota edges to AGY session segments.
//
// A segment is attributed to the consumption edge whose [StartTime, EndTime]
// window contains the segment's span (its first and last metered step). A
// segment that no edge contains is attributed to the edge it brackets (the
// segment's span covers the edge's whole window), which is the case where a
// long session spans a poll boundary. Each segment is attributed at most once,
// so the totals never double-count, and a segment that matches no edge lands
// in the explicit unattributed bucket instead of being reported as zero.
func AttributeAntigravity(edges []*quota.EdgeRecord, segments []local.AntigravitySegment) *AntigravityAttribution {
	segments = dedupeAntigravitySegments(segments)
	var agyEdges, burn []*quota.EdgeRecord
	for _, e := range edges {
		if e == nil || quota.NormalizePlanID(e.Plan) != "antigravity" {
			continue
		}
		agyEdges = append(agyEdges, e)
		if quota.EdgeCountsAsConsumption(e) {
			burn = append(burn, e)
		}
	}

	edgesOf := matchAntigravitySegments(agyEdges, burn, segments)
	var contribs []antigravityWindowContribution
	var unattrTok int64
	var unattrSegs int
	for i, seg := range segments {
		inVal, crVal, outVal, total := segmentTokenTotals(seg)
		matched := edgesOf[i]
		if len(matched) == 0 {
			unattrTok += total
			unattrSegs++
			continue
		}
		contribs = append(contribs, antigravityWindowContribution{
			seg:     seg,
			in:      inVal,
			cr:      crVal,
			out:     outVal,
			total:   total,
			matched: matched,
		})
	}

	rep := aggregateAntigravityWindow(agyEdges, nil, contribs)
	rep.Segments = len(segments)
	rep.UnattributedTokens = unattrTok
	rep.UnattributedSegments = unattrSegs
	notes := antigravityAttributionNotes(unattrSegs)
	if len(rep.Notes) > 0 {
		notes = append(notes, rep.Notes...)
	}
	rep.Notes = notes
	return rep
}

// AttributeAntigravityByWindow partitions antigravity quota edges by resets_at
// window and attributes AGY session segments within each window so edges are
// never pooled across resets. Returns an error if any single window's pooled
// delta exceeds 100%.
func AttributeAntigravityByWindow(edges []*quota.EdgeRecord, segments []local.AntigravitySegment) (*AntigravityWindowedAttribution, error) {
	segments = dedupeAntigravitySegments(segments)
	windows := PartitionEdgesByWindow(edges, "antigravity")

	var allAgyEdges, allBurn []*quota.EdgeRecord
	edgeToWin := make(map[*quota.EdgeRecord]int)
	for wi, w := range windows {
		for _, e := range w.Edges {
			edgeToWin[e] = wi
			allAgyEdges = append(allAgyEdges, e)
			if quota.EdgeCountsAsConsumption(e) {
				allBurn = append(allBurn, e)
			}
		}
	}

	edgesOf := matchAntigravitySegments(allAgyEdges, allBurn, segments)
	winContribs := make([][]antigravityWindowContribution, len(windows))
	var unattrTok int64
	var unattrSegs int

	for i, seg := range segments {
		inVal, crVal, outVal, total := segmentTokenTotals(seg)
		matched := edgesOf[i]
		if len(matched) == 0 {
			unattrTok += total
			unattrSegs++
			continue
		}

		// Group matched edges by window index while preserving first-seen window order.
		var winOrder []int
		winEdges := map[int][]*quota.EdgeRecord{}
		for _, e := range matched {
			wi := edgeToWin[e]
			if _, ok := winEdges[wi]; !ok {
				winOrder = append(winOrder, wi)
			}
			winEdges[wi] = append(winEdges[wi], e)
		}

		if len(winOrder) == 1 {
			wi := winOrder[0]
			winContribs[wi] = append(winContribs[wi], antigravityWindowContribution{
				seg:     seg,
				in:      inVal,
				cr:      crVal,
				out:     outVal,
				total:   total,
				matched: matched,
			})
			continue
		}

		sumDelta := 0.0
		for _, e := range matched {
			sumDelta += e.DeltaPercent
		}
		var priorIn, priorCr, priorOut, priorTotal int64
		for idx, wi := range winOrder {
			subEdges := winEdges[wi]
			var partIn, partCr, partOut, partTotal int64
			if idx == len(winOrder)-1 {
				partIn = inVal - priorIn
				partCr = crVal - priorCr
				partOut = outVal - priorOut
				partTotal = total - priorTotal
			} else {
				share := float64(len(subEdges)) / float64(len(matched))
				if sumDelta > 0 {
					subDelta := 0.0
					for _, e := range subEdges {
						subDelta += e.DeltaPercent
					}
					share = subDelta / sumDelta
				}
				partIn = int64(float64(inVal) * share)
				partCr = int64(float64(crVal) * share)
				partOut = int64(float64(outVal) * share)
				partTotal = partIn + partCr + partOut
				priorIn += partIn
				priorCr += partCr
				priorOut += partOut
				priorTotal += partTotal
			}
			winContribs[wi] = append(winContribs[wi], antigravityWindowContribution{
				seg:     seg,
				in:      partIn,
				cr:      partCr,
				out:     partOut,
				total:   partTotal,
				matched: subEdges,
			})
		}
	}

	out := &AntigravityWindowedAttribution{
		Plan:                 "antigravity",
		Windows:              make([]*AntigravityAttribution, 0, len(windows)),
		UnattributedTokens:   unattrTok,
		UnattributedSegments: unattrSegs,
		Notes:                antigravityAttributionNotes(unattrSegs),
	}
	for wi, w := range windows {
		winRep := aggregateAntigravityWindow(w.Edges, w.ResetsAt, winContribs[wi])
		if err := validateWindowDeltaPercent(winRep.Plan, winRep.ResetsAt, winRep.TotalDeltaPercent); err != nil {
			return nil, err
		}
		out.Windows = append(out.Windows, winRep)
	}
	return out, nil
}

func segmentTokenTotals(seg local.AntigravitySegment) (inVal, crVal, outVal, total int64) {
	if seg.Input != nil {
		inVal = *seg.Input
	}
	if seg.CacheRead != nil {
		crVal = *seg.CacheRead
	}
	if seg.Output != nil {
		outVal = *seg.Output
	}
	total = inVal + crVal + outVal
	return inVal, crVal, outVal, total
}

func antigravityAttributionNotes(unattributedSegments int) []string {
	notes := []string{
		"label->model mapping is operator-supplied, not measured: Gemini = unified Gemini pool (Flash + Hydrogen + Argon; historical pre-unification edges may still carry a separate Argon/Weekly label), Claude & GPT OSS = unused models",
	}
	if unattributedSegments > 0 {
		notes = append(notes, fmt.Sprintf("%d segment(s) fall outside every recorded consumption edge and are reported as unattributed, not zero", unattributedSegments))
	}
	return notes
}

// antigravityQuotaLag is the empirical +25s settlement lag between AGY brain
// transcript step timestamps and the Antigravity quota meter edge where that
// burn is observed.
const antigravityQuotaLag = 25 * time.Second

func matchAntigravitySegments(edges, burn []*quota.EdgeRecord, segments []local.AntigravitySegment) [][]*quota.EdgeRecord {
	// Sort a copy of burn chronologically by EndTime and deduplicate by EdgeID
	// so the accumulation-window loop and matched-edge pointers are consistent.
	sortedBurn := make([]*quota.EdgeRecord, 0, len(burn))
	seenBurnID := make(map[string]bool, len(burn))
	seenBurnPtr := make(map[*quota.EdgeRecord]bool, len(burn))
	for _, e := range burn {
		if e == nil || seenBurnPtr[e] {
			continue
		}
		if e.EdgeID != "" {
			if seenBurnID[e.EdgeID] {
				continue
			}
			seenBurnID[e.EdgeID] = true
		}
		seenBurnPtr[e] = true
		sortedBurn = append(sortedBurn, e)
	}
	sort.SliceStable(sortedBurn, func(i, j int) bool {
		if !sortedBurn[i].EndTime.Equal(sortedBurn[j].EndTime) {
			return sortedBurn[i].EndTime.Before(sortedBurn[j].EndTime)
		}
		return sortedBurn[i].StartTime.Before(sortedBurn[j].StartTime)
	})
	burn = sortedBurn

	// edgesOf maps a segment index to the consumption edge(s) it is attributed to.
	edgesOf := make([][]*quota.EdgeRecord, len(segments))
	for i, seg := range segments {
		first, last := seg.First, seg.Last
		if first.IsZero() {
			first = last
		}
		if last.IsZero() {
			last = first
		}
		if first.IsZero() {
			continue
		}
		first = first.Add(antigravityQuotaLag)
		last = last.Add(antigravityQuotaLag)
		for _, e := range burn {
			if !first.Before(e.StartTime) && !last.After(e.EndTime) {
				edgesOf[i] = []*quota.EdgeRecord{e}
				break
			}
		}
		if len(edgesOf[i]) > 0 {
			continue
		}
		// Bracketed: a long segment's span covers one or more poll edges;
		// distribute across every covered edge proportionally by DeltaPercent.
		var bracketed []*quota.EdgeRecord
		for _, e := range burn {
			if !first.After(e.StartTime) && !last.Before(e.EndTime) {
				bracketed = append(bracketed, e)
			}
		}
		if len(bracketed) > 0 {
			edgesOf[i] = bracketed
			continue
		}
		// Partial overlap: segment crosses one boundary of a short poll edge.
		var best *quota.EdgeRecord
		var bestOverlap time.Duration
		for _, e := range burn {
			if !first.Before(e.EndTime) || !last.After(e.StartTime) {
				continue
			}
			lo := first
			if e.StartTime.After(lo) {
				lo = e.StartTime
			}
			hi := last
			if e.EndTime.Before(hi) {
				hi = e.EndTime
			}
			if ov := hi.Sub(lo); ov > 0 && (best == nil || ov > bestOverlap) {
				best, bestOverlap = e, ov
			}
		}
		if best != nil {
			edgesOf[i] = []*quota.EdgeRecord{best}
			continue
		}
		// Accumulation window: segment ran during the plateau between the
		// previous same-window consumption tick and this tick (no reset between).
		var bestTick *quota.EdgeRecord
		for j, e := range burn {
			if last.After(e.EndTime) {
				continue
			}
			var prevEnd time.Time
			for k := j - 1; k >= 0; k-- {
				if labelKey(burn[k]) == labelKey(e) {
					prevEnd = burn[k].EndTime
					break
				}
			}
			if prevEnd.IsZero() || first.Before(prevEnd) {
				continue
			}
			if e.EndTime.Sub(prevEnd) > 5*time.Hour {
				continue
			}
			hasReset := false
			for _, re := range edges {
				if re != nil && quota.NormalizePlanID(re.Plan) == "antigravity" && !quota.EdgeCountsAsConsumption(re) &&
					re.EndTime.After(prevEnd) && !re.EndTime.After(e.EndTime) && labelKey(re) == labelKey(e) {
					hasReset = true
					break
				}
			}
			if hasReset {
				continue
			}
			if bestTick == nil || e.EndTime.Before(bestTick.EndTime) {
				bestTick = e
			}
		}
		if bestTick != nil {
			edgesOf[i] = []*quota.EdgeRecord{bestTick}
		}
	}
	return edgesOf
}

func aggregateAntigravityWindow(windowEdges []*quota.EdgeRecord, resetsAt *time.Time, contribs []antigravityWindowContribution) *AntigravityAttribution {
	rep := &AntigravityAttribution{
		Plan:     "antigravity",
		ResetsAt: resetsAt,
		Edges:    len(windowEdges),
		Segments: len(contribs),
	}
	var burn []*quota.EdgeRecord
	seenBurnID := map[string]bool{}
	seenBurnPtr := map[*quota.EdgeRecord]bool{}
	for _, e := range windowEdges {
		if !quota.EdgeCountsAsConsumption(e) || seenBurnPtr[e] {
			continue
		}
		if e.EdgeID != "" {
			if seenBurnID[e.EdgeID] {
				continue
			}
			seenBurnID[e.EdgeID] = true
		}
		seenBurnPtr[e] = true
		burn = append(burn, e)
		rep.ConsumptionEdges++
		rep.TotalDeltaPercent += e.DeltaPercent
	}

	type modelKey struct{ model, level string }
	type projectModelKey struct{ repo, model, level string }
	models := map[modelKey]*AntigravityModelAttribution{}
	modelSessions := map[modelKey]map[string]bool{}
	projectModels := map[projectModelKey]*AntigravityProjectModelAttribution{}
	pmSessions := map[projectModelKey]map[string]bool{}
	labels := map[string]*AntigravityLabelAttribution{}
	labelEdges := map[string]map[string]bool{}
	labelBurn := map[string][]*quota.EdgeRecord{}
	for _, e := range burn {
		lk := labelKey(e)
		l := labels[lk]
		if l == nil {
			l = &AntigravityLabelAttribution{
				Label:         e.HeadlineWindowLabel,
				WindowMinutes: e.WindowMinutes,
				Models:        antigravityLabelModels[e.HeadlineWindowLabel],
			}
			labels[lk] = l
			labelEdges[lk] = map[string]bool{}
		}
		if e.EdgeID == "" || !labelEdges[lk][e.EdgeID] {
			if e.EdgeID != "" {
				labelEdges[lk][e.EdgeID] = true
			}
			l.Edges++
			l.DeltaPercent += e.DeltaPercent
			labelBurn[lk] = append(labelBurn[lk], e)
		}
	}
	matchedEdge := map[*quota.EdgeRecord]bool{}
	matchedEdgeID := map[string]bool{}
	edgeModels := map[*quota.EdgeRecord]map[modelKey]bool{}
	edgeProjectModels := map[*quota.EdgeRecord]map[projectModelKey]bool{}

	for _, c := range contribs {
		seg := c.seg
		rep.AttributedTokens += c.total
		k := modelKey{seg.Model, seg.ReasoningLevel}
		m := models[k]
		if m == nil {
			m = &AntigravityModelAttribution{Model: seg.Model, ReasoningLevel: seg.ReasoningLevel}
			models[k] = m
			modelSessions[k] = map[string]bool{}
		}
		m.Segments++
		modelSessions[k][seg.Session] = true
		m.Input += c.in
		m.CacheRead += c.cr
		m.Output += c.out
		m.Total += c.total

		repo := seg.Repo
		if repo == "" {
			repo = "unknown"
		}
		pk := projectModelKey{repo, seg.Model, seg.ReasoningLevel}
		pm := projectModels[pk]
		if pm == nil {
			pm = &AntigravityProjectModelAttribution{Repo: repo, Model: seg.Model, ReasoningLevel: seg.ReasoningLevel}
			projectModels[pk] = pm
			pmSessions[pk] = map[string]bool{}
		}
		pm.Segments++
		pmSessions[pk][seg.Session] = true
		pm.Input += c.in
		pm.CacheRead += c.cr
		pm.Output += c.out
		pm.Total += c.total

		matched := c.matched
		sumDelta := 0.0
		for _, e := range matched {
			sumDelta += e.DeltaPercent
		}
		for idx, e := range matched {
			share := 1.0 / float64(len(matched))
			if sumDelta > 0 {
				share = e.DeltaPercent / sumDelta
			}
			partTok := int64(float64(c.total) * share)
			if idx == len(matched)-1 {
				// Avoid rounding drift on single-edge or final slice.
				var prior int64
				for j := 0; j < idx; j++ {
					s2 := 1.0 / float64(len(matched))
					if sumDelta > 0 {
						s2 = matched[j].DeltaPercent / sumDelta
					}
					prior += int64(float64(c.total) * s2)
				}
				partTok = c.total - prior
			}
			matchedEdge[e] = true
			if e.EdgeID != "" {
				matchedEdgeID[e.EdgeID] = true
			}
			lk := labelKey(e)
			labels[lk].AttributedTokens += partTok
			if edgeModels[e] == nil {
				edgeModels[e] = map[modelKey]bool{}
			}
			edgeModels[e][k] = true
			if edgeProjectModels[e] == nil {
				edgeProjectModels[e] = map[projectModelKey]bool{}
			}
			edgeProjectModels[e][pk] = true
		}
	}

	for k, m := range models {
		m.Sessions = len(modelSessions[k])
		for _, e := range burn {
			if edgeModels[e][k] {
				m.Edges++
				m.DeltaPercent += e.DeltaPercent
			}
		}
		if m.DeltaPercent > 0 {
			m.TokensPerPercent = float64(m.Total) / m.DeltaPercent
			if m.Total > 0 {
				m.PercentPerMtok = m.DeltaPercent / (float64(m.Total) / 1e6)
			}
		}
		rep.Models = append(rep.Models, *m)
	}
	sort.Slice(rep.Models, func(i, j int) bool { return rep.Models[i].Total > rep.Models[j].Total })

	for pk, pm := range projectModels {
		pm.Sessions = len(pmSessions[pk])
		for _, e := range burn {
			if edgeProjectModels[e][pk] {
				pm.Edges++
				pm.DeltaPercent += e.DeltaPercent
			}
		}
		if pm.DeltaPercent > 0 {
			pm.TokensPerPercent = float64(pm.Total) / pm.DeltaPercent
			if pm.Total > 0 {
				pm.PercentPerMtok = pm.DeltaPercent / (float64(pm.Total) / 1e6)
			}
		}
		if rep.AttributedTokens > 0 {
			pm.SharePercent = float64(pm.Total) * 100 / float64(rep.AttributedTokens)
		}
		rep.ProjectModels = append(rep.ProjectModels, *pm)
	}
	sort.Slice(rep.ProjectModels, func(i, j int) bool { return rep.ProjectModels[i].Total > rep.ProjectModels[j].Total })

	for lk, l := range labels {
		for _, e := range labelBurn[lk] {
			if !matchedEdge[e] && (e.EdgeID == "" || !matchedEdgeID[e.EdgeID]) {
				l.UnattributedEdges++
			}
		}
		l.NoSessionEvidence = l.Edges > 0 && l.UnattributedEdges == l.Edges
		rep.UnattributedEdges += l.UnattributedEdges
		if l.DeltaPercent > 0 {
			l.TokensPerPercent = float64(l.AttributedTokens) / l.DeltaPercent
			if l.AttributedTokens > 0 {
				l.PercentPerMtok = l.DeltaPercent / (float64(l.AttributedTokens) / 1e6)
			}
		}
		rep.Labels = append(rep.Labels, *l)
	}
	rep.NoSessionEvidence = rep.ConsumptionEdges > 0 && rep.UnattributedEdges == rep.ConsumptionEdges
	sort.Slice(rep.Labels, func(i, j int) bool {
		if rep.Labels[i].WindowMinutes != rep.Labels[j].WindowMinutes {
			return rep.Labels[i].WindowMinutes < rep.Labels[j].WindowMinutes
		}
		return rep.Labels[i].Label < rep.Labels[j].Label
	})

	if rep.NoSessionEvidence {
		rep.Notes = append(rep.Notes, fmt.Sprintf("%d consumption edge(s) recorded across %d quota window(s) have no matching session evidence", rep.ConsumptionEdges, len(rep.Labels)))
	} else if rep.UnattributedEdges > 0 {
		rep.Notes = append(rep.Notes, fmt.Sprintf("%d of %d consumption edge(s) have no matching session evidence", rep.UnattributedEdges, rep.ConsumptionEdges))
	}
	return rep
}

// labelKey names one telemetry window series: the reported label plus its
// window length, the same identity the tracker keys per-window edges by.
func labelKey(e *quota.EdgeRecord) string {
	return fmt.Sprintf("%s/%d", e.HeadlineWindowLabel, e.WindowMinutes)
}

// RenderAntigravityAttribution prints the antigravity correlate report.
func RenderAntigravityAttribution(w io.Writer, rep *AntigravityAttribution) {
	renderAntigravityBlock(w, rep, true)
}

// RenderAntigravityWindowedAttribution prints one antigravity attribution
// block per quota window (resets_at), plus global unattributed tokens and notes.
func RenderAntigravityWindowedAttribution(w io.Writer, rep *AntigravityWindowedAttribution) {
	if len(rep.Windows) == 0 {
		fmt.Fprintf(w, "=== ANTIGRAVITY QUOTA / AGY TOKEN ATTRIBUTION ===\n")
		fmt.Fprintf(w, "Plan:                  %s\n", rep.Plan)
		fmt.Fprintf(w, "Recorded Edges:        0 (0 consumption edges)\n")
		fmt.Fprintf(w, "Unattributed Tokens:   %d (%s, %d segment(s))\n", rep.UnattributedTokens, FormatBigNumber(rep.UnattributedTokens), rep.UnattributedSegments)
		for _, n := range rep.Notes {
			fmt.Fprintf(w, "note: %s\n", n)
		}
		return
	}
	for i, win := range rep.Windows {
		if i > 0 {
			fmt.Fprintln(w)
		}
		renderAntigravityBlock(w, win, false)
	}
	fmt.Fprintf(w, "------------------------------------------\n")
	fmt.Fprintf(w, "Unattributed Tokens:   %d (%s, %d segment(s))\n", rep.UnattributedTokens, FormatBigNumber(rep.UnattributedTokens), rep.UnattributedSegments)
	for _, n := range rep.Notes {
		fmt.Fprintf(w, "note: %s\n", n)
	}
}

func renderAntigravityBlock(w io.Writer, rep *AntigravityAttribution, includeFooter bool) {
	fmt.Fprintf(w, "=== ANTIGRAVITY QUOTA / AGY TOKEN ATTRIBUTION ===\n")
	fmt.Fprintf(w, "Plan:                  %s\n", rep.Plan)
	if rep.ResetsAt != nil {
		fmt.Fprintf(w, "Window Resets At:      %s\n", rep.ResetsAt.UTC().Format(time.RFC3339))
	}
	fmt.Fprintf(w, "Recorded Edges:        %d (%d consumption edges)\n", rep.Edges, rep.ConsumptionEdges)
	fmt.Fprintf(w, "Total Quota Consumed:  %.1f%%\n", rep.TotalDeltaPercent)
	fmt.Fprintf(w, "Attributed Tokens:     %d (%s)\n", rep.AttributedTokens, FormatBigNumber(rep.AttributedTokens))
	if includeFooter {
		fmt.Fprintf(w, "Unattributed Tokens:   %d (%s, %d segment(s))\n", rep.UnattributedTokens, FormatBigNumber(rep.UnattributedTokens), rep.UnattributedSegments)
	}
	if rep.NoSessionEvidence {
		fmt.Fprintf(w, "Session Evidence:      none (%d consumption edge(s) with no matching session segments)\n", rep.UnattributedEdges)
	} else if rep.UnattributedEdges > 0 {
		fmt.Fprintf(w, "Unattributed Edges:    %d of %d consumption edge(s) have no matching session evidence\n", rep.UnattributedEdges, rep.ConsumptionEdges)
	}
	if rep.TotalDeltaPercent > 0 && rep.AttributedTokens > 0 {
		fmt.Fprintf(w, "Tokens / 1%%:           %s\n", FormatBigNumber(int64(float64(rep.AttributedTokens)/rep.TotalDeltaPercent)))
		fmt.Fprintf(w, "%% / Mtok:              %.4f\n", rep.TotalDeltaPercent/(float64(rep.AttributedTokens)/1e6))
	}
	if len(rep.Models) > 0 {
		fmt.Fprintf(w, "------------------------------------------\n")
		fmt.Fprintf(w, "%-28s %-8s %10s %10s %10s %10s %8s %10s\n", "MODEL", "LEVEL", "INPUT", "CACHE", "OUTPUT", "TOTAL", "EDGES", "TOK/1%")
		for _, m := range rep.Models {
			fmt.Fprintf(w, "%-28s %-8s %10d %10d %10d %10d %8d %10s\n", m.Model, m.ReasoningLevel, m.Input, m.CacheRead, m.Output, m.Total, m.Edges, FormatBigNumber(int64(m.TokensPerPercent)))
		}
	}
	if len(rep.ProjectModels) > 0 {
		fmt.Fprintf(w, "------------------------------------------\n")
		fmt.Fprintf(w, "%-26s %-24s %-8s %10s %7s %8s %10s\n", "PROJECT", "MODEL", "LEVEL", "TOTAL", "SHARE%", "EDGES", "TOK/1%")
		for _, pm := range rep.ProjectModels {
			fmt.Fprintf(w, "%-26s %-24s %-8s %10s %6.1f%% %8d %10s\n", pm.Repo, pm.Model, pm.ReasoningLevel, FormatBigNumber(pm.Total), pm.SharePercent, pm.Edges, FormatBigNumber(int64(pm.TokensPerPercent)))
		}
	}
	if len(rep.Labels) > 0 {
		fmt.Fprintf(w, "------------------------------------------\n")
		fmt.Fprintf(w, "%-20s %8s %8s %10s %10s %10s  %s\n", "WINDOW LABEL", "MINUTES", "EDGES", "DELTA%", "TOKENS", "%/MTOK", "EVIDENCE")
		for _, l := range rep.Labels {
			evidence := "matched"
			if l.NoSessionEvidence {
				evidence = "no session evidence"
			} else if l.UnattributedEdges > 0 {
				evidence = fmt.Sprintf("partial (%d/%d edges unmatched)", l.UnattributedEdges, l.Edges)
			}
			fmt.Fprintf(w, "%-20s %8d %8d %10.1f %10d %10.4f  %s\n", l.Label, l.WindowMinutes, l.Edges, l.DeltaPercent, l.AttributedTokens, l.PercentPerMtok, evidence)
		}
	}
	if includeFooter {
		for _, n := range rep.Notes {
			fmt.Fprintf(w, "note: %s\n", n)
		}
	}
}

// dedupeAntigravitySegments collapses identical segments discovered across
// multiple homes that share/mount the same .gemini/antigravity-cli store,
// preferring a concrete repo label over generic home labels (LOCAL/HOST/DOTFILES).
func dedupeAntigravitySegments(segments []local.AntigravitySegment) []local.AntigravitySegment {
	type segKey struct {
		session, model, level string
		first, last           int64
		steps, metered        int
		in, cr, out           int64
	}
	val := func(p *int64) int64 {
		if p == nil {
			return -1
		}
		return *p
	}
	rankRepo := func(r string) int {
		switch r {
		case "", "unknown":
			return 0
		case "LOCAL", "HOST", "DOTFILES":
			return 1
		default:
			return 2
		}
	}
	idxByKey := make(map[segKey]int, len(segments))
	out := make([]local.AntigravitySegment, 0, len(segments))
	for _, s := range segments {
		k := segKey{
			session: s.Session,
			model:   s.Model,
			level:   s.ReasoningLevel,
			first:   s.First.UnixNano(),
			last:    s.Last.UnixNano(),
			steps:   s.Steps,
			metered: s.Metered,
			in:      val(s.Input),
			cr:      val(s.CacheRead),
			out:     val(s.Output),
		}
		if idx, exists := idxByKey[k]; exists {
			if rankRepo(s.Repo) > rankRepo(out[idx].Repo) {
				out[idx] = s
			} else if rankRepo(s.Repo) == rankRepo(out[idx].Repo) && out[idx].Workspace == "" && s.Workspace != "" {
				out[idx].Workspace = s.Workspace
			}
			continue
		}
		idxByKey[k] = len(out)
		out = append(out, s)
	}
	return out
}
