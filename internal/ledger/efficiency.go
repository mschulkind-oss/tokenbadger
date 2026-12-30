package ledger

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
)

const (
	// DefaultIdleThresholdMS is the default inter-event gap (15m) classified as idle_ms outside active_ms.
	DefaultIdleThresholdMS int64 = 15 * 60 * 1000
	// DefaultRetryBackoffMaxMS is the default max gap (60s) after a 429/5xx response classified as retry_ms.
	DefaultRetryBackoffMaxMS int64 = 60 * 1000

	timingSourceWireEnriched = "wire_enriched"
	timingSourceFactsOnly    = "facts_only"

	retryAbsorbWindowMS int64 = 60 * 1000
)

// SessionTimeBreakdownOptions configures SessionTimeBreakdown.
type SessionTimeBreakdownOptions struct {
	SinceMS           int64
	UntilMS           int64
	Agent             string
	Provider          string
	SessionID         string
	IdleThresholdMS   int64
	RetryBackoffMaxMS int64
}

// SessionTimeBreakdownReport summarizes wall-clock time across sessions in [SinceMS, UntilMS).
type SessionTimeBreakdownReport struct {
	SinceMS           int64              `json:"since_ms"`
	UntilMS           int64              `json:"until_ms"`
	IdleThresholdMS   int64              `json:"idle_threshold_ms"`
	RetryBackoffMaxMS int64              `json:"retry_backoff_max_ms"`
	TimingSource      string             `json:"timing_source"`
	TranscriptFacts   int                `json:"transcript_facts"`
	WireCoveragePct   float64            `json:"wire_coverage_pct"`
	ResourceCoverage  bool               `json:"resource_coverage"`
	Sessions          int                `json:"sessions"`
	Events            int                `json:"events"`
	UndatedExcluded   int                `json:"undated_excluded"`
	MissingTTFTCount  int                `json:"missing_ttft_count"`
	ActiveMS          int64              `json:"active_ms"`
	IdleMS            int64              `json:"idle_ms"`
	WallClockMS       int64              `json:"wall_clock_ms"`
	TTFTMS            int64              `json:"ttft_ms"`
	StreamingMS       int64              `json:"streaming_ms"`
	RetryMS           int64              `json:"retry_ms"`
	LocalExecMS       int64              `json:"local_exec_ms"`
	LocalComputeMS    *int64             `json:"local_compute_ms"`
	LocalWaitMS       *int64             `json:"local_wait_ms"`
	TTFTPct           *float64           `json:"ttft_pct"`
	StreamingPct      *float64           `json:"streaming_pct"`
	RetryPct          *float64           `json:"retry_pct"`
	LocalExecPct      *float64           `json:"local_exec_pct"`
	LocalComputePct   *float64           `json:"local_compute_pct"`
	LocalWaitPct      *float64           `json:"local_wait_pct"`
	BySession         []SessionBreakdown `json:"by_session"`
}

// MeasuredWireCoveragePct distinguishes an empty denominator from measured zero.
// WireCoveragePct stays numeric in JSON for compatibility.
func (r SessionTimeBreakdownReport) MeasuredWireCoveragePct() *float64 {
	if r.TranscriptFacts == 0 {
		return nil
	}
	return &r.WireCoveragePct
}

// SessionBreakdown holds wall-clock breakdown metrics for one transcript or synthetic wire session.
type SessionBreakdown struct {
	SessionID           string   `json:"session_id"`
	Agent               string   `json:"agent"`
	Workspace           string   `json:"workspace"`
	Synthetic           bool     `json:"synthetic"`
	TimingSource        string   `json:"timing_source"`
	FirstMS             int64    `json:"first_ms"`
	LastMS              int64    `json:"last_ms"`
	Events              int      `json:"events"`
	MatchedWireEvents   int      `json:"matched_wire_events"`
	AbsorbedRetryEvents int      `json:"absorbed_retry_events"`
	MissingTTFTCount    int      `json:"missing_ttft_count"`
	ActiveMS            int64    `json:"active_ms"`
	IdleMS              int64    `json:"idle_ms"`
	WallClockMS         int64    `json:"wall_clock_ms"`
	TTFTMS              int64    `json:"ttft_ms"`
	StreamingMS         int64    `json:"streaming_ms"`
	RetryMS             int64    `json:"retry_ms"`
	LocalExecMS         int64    `json:"local_exec_ms"`
	LocalComputeMS      *int64   `json:"local_compute_ms"`
	LocalWaitMS         *int64   `json:"local_wait_ms"`
	ResourceCoverage    bool     `json:"resource_coverage"`
	TTFTPct             *float64 `json:"ttft_pct"`
	StreamingPct        *float64 `json:"streaming_pct"`
	RetryPct            *float64 `json:"retry_pct"`
	LocalExecPct        *float64 `json:"local_exec_pct"`
}

// SessionTimeBreakdown computes non-overlapping wall-clock time breakdown across
// wire_events, facts+runs, and optional resource_samples.
func (s *Store) SessionTimeBreakdown(ctx context.Context, opts SessionTimeBreakdownOptions) (SessionTimeBreakdownReport, error) {
	return sessionTimeBreakdown(ctx, s.db, opts)
}

// SessionTimeBreakdown computes non-overlapping wall-clock time breakdown across
// wire_events, facts+runs, and optional resource_samples.
func (r *Reader) SessionTimeBreakdown(ctx context.Context, opts SessionTimeBreakdownOptions) (SessionTimeBreakdownReport, error) {
	return sessionTimeBreakdown(ctx, r.db, opts)
}

type effFactRow struct {
	factID        int64
	harness       string
	sessionID     string
	workspace     string
	atMS          int64
	model         string
	bedrock       int
	otherProvider string
	wireEventID   string
	wireAtMS      int64
	wireProvider  string
	wireModel     string
	ttftMS        sql.NullInt64
	durationMS    sql.NullInt64
	httpStatus    int
}

type effWireRow struct {
	eventID    string
	atMS       int64
	provider   string
	model      string
	ttftMS     sql.NullInt64
	durationMS sql.NullInt64
	httpStatus int
	pid        int64
	comm       string
	agent      string
	cwd        string
	absorbed   bool
}

type effSessionGroup struct {
	sessionID           string
	agent               string
	workspace           string
	synthetic           bool
	firstMS             int64
	lastMS              int64
	matchedWireEvents   int
	absorbedRetryEvents int
	events              []timelineEvent
}

type timelineEvent struct {
	AtMS       int64
	DurationMS int64
	TTFTMS     int64
	HTTPStatus int
	Provider   string
	Model      string
	HasWire    bool
}

const (
	spanBucketLocalExec = 1
	spanBucketStreaming = 2
	spanBucketTTFT      = 3
	spanBucketRetry     = 4
)

type timelineSpan struct {
	StartMS int64
	EndMS   int64
	Bucket  int
}

type timelineGap struct {
	StartMS int64
	EndMS   int64
}

type timelinePartition struct {
	TTFTMS           int64
	StreamingMS      int64
	RetryMS          int64
	LocalExecMS      int64
	IdleMS           int64
	ActiveMS         int64
	MissingTTFTCount int
	FirstMS          int64
	LastMS           int64
	LocalExecGaps    []timelineGap
}

func sessionTimeBreakdown(ctx context.Context, db *sql.DB, opts SessionTimeBreakdownOptions) (SessionTimeBreakdownReport, error) {
	if opts.IdleThresholdMS <= 0 {
		opts.IdleThresholdMS = DefaultIdleThresholdMS
	}
	if opts.RetryBackoffMaxMS <= 0 {
		opts.RetryBackoffMaxMS = DefaultRetryBackoffMaxMS
	}

	out := SessionTimeBreakdownReport{
		SinceMS:           opts.SinceMS,
		UntilMS:           opts.UntilMS,
		IdleThresholdMS:   opts.IdleThresholdMS,
		RetryBackoffMaxMS: opts.RetryBackoffMaxMS,
		TimingSource:      timingSourceFactsOnly,
		BySession:         []SessionBreakdown{},
	}

	undated, err := countUndatedFacts(ctx, db, opts)
	if err != nil {
		return out, err
	}
	out.UndatedExcluded = undated

	hasWireTable, err := ledgerTableExists(ctx, db, "wire_events")
	if err != nil {
		return out, err
	}

	factRows, err := loadEfficiencyFacts(ctx, db, opts, hasWireTable)
	if err != nil {
		return out, err
	}

	var unmatchedWire []effWireRow
	if hasWireTable {
		unmatchedWire, err = loadUnmatchedWireEvents(ctx, db, opts.SinceMS, opts.UntilMS)
		if err != nil {
			return out, err
		}
	}

	matchedFacts := 0
	factWireCount := make(map[int64]int)
	for _, fr := range factRows {
		if fr.wireEventID != "" {
			factWireCount[fr.factID]++
		}
	}
	seenFact := make(map[int64]struct{})
	seenMatchedFact := make(map[int64]struct{})

	// Group transcript facts by (harness, session_id).
	type sessKey struct {
		harness   string
		sessionID string
	}
	sessOrder := []sessKey{}
	sessMap := map[sessKey]*effSessionGroup{}

	for _, fr := range factRows {
		prov := effectiveFactProvider(fr.wireProvider, fr.bedrock, fr.otherProvider, fr.harness)
		// A wire endpoint (openai) need not identify the requested subscription
		// (openai-codex). Keep the endpoint for retry classification only.
		requested := prov
		if fr.otherProvider != "" && fr.otherProvider != "?" {
			requested = fr.otherProvider
		}
		if opts.Provider != "" && !strings.EqualFold(requested, opts.Provider) {
			continue
		}
		if _, ok := seenFact[fr.factID]; !ok {
			seenFact[fr.factID] = struct{}{}
			out.TranscriptFacts++
		}
		hasWire := fr.wireEventID != ""
		if hasWire {
			if _, ok := seenMatchedFact[fr.factID]; !ok {
				seenMatchedFact[fr.factID] = struct{}{}
				matchedFacts++
			}
		}

		k := sessKey{harness: fr.harness, sessionID: fr.sessionID}
		g, ok := sessMap[k]
		if !ok {
			g = &effSessionGroup{
				sessionID: fr.sessionID,
				agent:     fr.harness,
				workspace: fr.workspace,
			}
			sessMap[k] = g
			sessOrder = append(sessOrder, k)
		} else if g.workspace == "" && fr.workspace != "" {
			g.workspace = fr.workspace
		}

		evAtMS := fr.atMS
		if hasWire && factWireCount[fr.factID] > 1 && fr.wireAtMS > 0 {
			// Wire events record request START (req.startedAtMs), whereas
			// timelineEvent.AtMS is the completion timestamp (evStartMS subtracts
			// DurationMS). Convert START+duration to completion; when duration is
			// missing or non-positive, treat the stage as instantaneous at wire.at_ms.
			evAtMS = fr.wireAtMS
			if fr.durationMS.Valid && fr.durationMS.Int64 > 0 {
				evAtMS += fr.durationMS.Int64
			}
		}
		ev := timelineEvent{
			AtMS:     evAtMS,
			Provider: prov,
			Model:    fr.model,
			HasWire:  hasWire,
		}
		if hasWire {
			g.matchedWireEvents++
			if fr.durationMS.Valid {
				ev.DurationMS = fr.durationMS.Int64
			}
			if fr.ttftMS.Valid {
				ev.TTFTMS = fr.ttftMS.Int64
			}
			ev.HTTPStatus = fr.httpStatus
			if fr.wireModel != "" {
				ev.Model = fr.wireModel
			}
		}

		startMS := evStartMS(ev)
		if len(g.events) == 0 || startMS < g.firstMS {
			g.firstMS = startMS
		}
		if len(g.events) == 0 || ev.AtMS > g.lastMS {
			g.lastMS = ev.AtMS
		}
		g.events = append(g.events, ev)
	}

	if out.TranscriptFacts > 0 {
		out.WireCoveragePct = float64(matchedFacts) / float64(out.TranscriptFacts) * 100.0
	}

	// Absorb nearby unmatched non-2xx retries into matching transcript sessions.
	if len(sessOrder) > 0 && len(unmatchedWire) > 0 {
		for i := range unmatchedWire {
			w := &unmatchedWire[i]
			if w.httpStatus < 400 {
				continue
			}
			if opts.Provider != "" && !strings.EqualFold(w.provider, opts.Provider) {
				continue
			}
			bestIdx := -1
			bestScore := -1
			bestDist := int64(0)
			for idx, k := range sessOrder {
				g := sessMap[k]
				if w.atMS < g.firstMS-retryAbsorbWindowMS || w.atMS > g.lastMS+retryAbsorbWindowMS {
					continue
				}
				agentMatch := w.agent != "" && strings.EqualFold(w.agent, g.agent)
				cwdMatch := w.cwd != "" && g.workspace != "" && w.cwd == g.workspace
				if !agentMatch && !cwdMatch {
					continue
				}
				score := 1
				if agentMatch && cwdMatch {
					score = 2
				}
				dist := abs64(w.atMS - g.lastMS)
				if w.atMS >= g.firstMS && w.atMS <= g.lastMS {
					dist = 0
				} else if w.atMS < g.firstMS {
					dist = g.firstMS - w.atMS
				}
				if bestIdx == -1 || score > bestScore || (score == bestScore && dist < bestDist) {
					bestIdx = idx
					bestScore = score
					bestDist = dist
				}
			}
			if bestIdx >= 0 {
				w.absorbed = true
				g := sessMap[sessOrder[bestIdx]]
				g.absorbedRetryEvents++
				ev := wireRowToTimelineEvent(*w)
				g.events = append(g.events, ev)
			}
		}
	}

	var sessions []*effSessionGroup
	for _, k := range sessOrder {
		sessions = append(sessions, sessMap[k])
	}

	// Group remaining unmatched wire events by (agent, cwd) or fallback (comm, pid).
	if len(unmatchedWire) > 0 {
		synthetic := buildSyntheticWireSessions(unmatchedWire, opts)
		sessions = append(sessions, synthetic...)
	}

	if len(sessions) == 0 {
		return out, nil
	}

	// Query resource_samples once for the window to support optional compute/wait split.
	samples, err := queryResourceSamples(ctx, db, ResourceSampleQuery{
		SinceMS: opts.SinceMS,
		UntilMS: opts.UntilMS,
	})
	if err != nil {
		return out, err
	}
	hasResources := len(samples) > 0
	out.ResourceCoverage = hasResources

	var totalLocalComputeMS, totalLocalWaitMS int64

	for _, g := range sessions {
		part := partitionSessionTimeline(g.events, opts.IdleThresholdMS, opts.RetryBackoffMaxMS)

		source := timingSourceFactsOnly
		if g.synthetic || g.matchedWireEvents > 0 || g.absorbedRetryEvents > 0 {
			source = timingSourceWireEnriched
			out.TimingSource = source
		}
		sb := SessionBreakdown{
			SessionID:           g.sessionID,
			Agent:               g.agent,
			Workspace:           g.workspace,
			Synthetic:           g.synthetic,
			TimingSource:        source,
			FirstMS:             part.FirstMS,
			LastMS:              part.LastMS,
			Events:              len(g.events),
			MatchedWireEvents:   g.matchedWireEvents,
			AbsorbedRetryEvents: g.absorbedRetryEvents,
			MissingTTFTCount:    part.MissingTTFTCount,
			ActiveMS:            part.ActiveMS,
			IdleMS:              part.IdleMS,
			WallClockMS:         part.ActiveMS + part.IdleMS,
			TTFTMS:              part.TTFTMS,
			StreamingMS:         part.StreamingMS,
			RetryMS:             part.RetryMS,
			LocalExecMS:         part.LocalExecMS,
			ResourceCoverage:    hasResources,
		}
		if part.ActiveMS > 0 {
			sb.TTFTPct = ptrFloat64(float64(part.TTFTMS) / float64(part.ActiveMS) * 100.0)
			sb.StreamingPct = ptrFloat64(float64(part.StreamingMS) / float64(part.ActiveMS) * 100.0)
			sb.RetryPct = ptrFloat64(float64(part.RetryMS) / float64(part.ActiveMS) * 100.0)
			sb.LocalExecPct = ptrFloat64(float64(part.LocalExecMS) / float64(part.ActiveMS) * 100.0)
		}
		if hasResources {
			lc, lw := splitLocalExecWithResources(part.LocalExecGaps, samples, g.agent)
			sb.LocalComputeMS = &lc
			sb.LocalWaitMS = &lw
			totalLocalComputeMS += lc
			totalLocalWaitMS += lw
		}

		out.BySession = append(out.BySession, sb)
		out.Events += sb.Events
		out.MissingTTFTCount += sb.MissingTTFTCount
		out.ActiveMS += sb.ActiveMS
		out.IdleMS += sb.IdleMS
		out.TTFTMS += sb.TTFTMS
		out.StreamingMS += sb.StreamingMS
		out.RetryMS += sb.RetryMS
		out.LocalExecMS += sb.LocalExecMS
	}

	sort.Slice(out.BySession, func(i, j int) bool {
		if out.BySession[i].FirstMS != out.BySession[j].FirstMS {
			return out.BySession[i].FirstMS < out.BySession[j].FirstMS
		}
		return out.BySession[i].SessionID < out.BySession[j].SessionID
	})

	out.Sessions = len(out.BySession)
	out.WallClockMS = out.ActiveMS + out.IdleMS
	if hasResources {
		out.LocalComputeMS = &totalLocalComputeMS
		out.LocalWaitMS = &totalLocalWaitMS
	}
	if out.ActiveMS > 0 {
		out.TTFTPct = ptrFloat64(float64(out.TTFTMS) / float64(out.ActiveMS) * 100.0)
		out.StreamingPct = ptrFloat64(float64(out.StreamingMS) / float64(out.ActiveMS) * 100.0)
		out.RetryPct = ptrFloat64(float64(out.RetryMS) / float64(out.ActiveMS) * 100.0)
		out.LocalExecPct = ptrFloat64(float64(out.LocalExecMS) / float64(out.ActiveMS) * 100.0)
		if hasResources {
			out.LocalComputePct = ptrFloat64(float64(totalLocalComputeMS) / float64(out.ActiveMS) * 100.0)
			out.LocalWaitPct = ptrFloat64(float64(totalLocalWaitMS) / float64(out.ActiveMS) * 100.0)
		}
	}

	return out, nil
}

func buildSyntheticWireSessions(unmatched []effWireRow, opts SessionTimeBreakdownOptions) []*effSessionGroup {
	type groupKey struct {
		hasAgent bool
		primary  string
		second   string
		pid      int64
	}
	order := []groupKey{}
	groups := map[groupKey][]effWireRow{}

	for _, w := range unmatched {
		if w.absorbed {
			continue
		}
		if opts.Provider != "" && !strings.EqualFold(w.provider, opts.Provider) {
			continue
		}
		agentLabel := w.agent
		if agentLabel == "" {
			agentLabel = w.comm
		}
		if opts.Agent != "" && !strings.EqualFold(agentLabel, opts.Agent) {
			continue
		}
		var k groupKey
		if w.agent != "" {
			k = groupKey{hasAgent: true, primary: w.agent, second: w.cwd}
		} else {
			k = groupKey{hasAgent: false, primary: w.comm, pid: w.pid}
		}
		if _, ok := groups[k]; !ok {
			order = append(order, k)
		}
		groups[k] = append(groups[k], w)
	}

	var out []*effSessionGroup
	for _, k := range order {
		rows := groups[k]
		sort.Slice(rows, func(i, j int) bool {
			if rows[i].atMS != rows[j].atMS {
				return rows[i].atMS < rows[j].atMS
			}
			return rows[i].eventID < rows[j].eventID
		})

		chunks := [][]effWireRow{{rows[0]}}
		for i := 1; i < len(rows); i++ {
			prev := rows[i-1]
			curr := rows[i]
			prevEnd := prev.atMS
			if prev.durationMS.Valid && prev.durationMS.Int64 > 0 {
				prevEnd += prev.durationMS.Int64
			}
			gap := curr.atMS - prevEnd
			if gap > opts.IdleThresholdMS {
				chunks = append(chunks, []effWireRow{curr})
			} else {
				last := len(chunks) - 1
				chunks[last] = append(chunks[last], curr)
			}
		}

		for idx, chunk := range chunks {
			var sid, agent, ws string
			if k.hasAgent {
				agent = k.primary
				ws = k.second
				wsLabel := ws
				if wsLabel == "" {
					wsLabel = "-"
				}
				sid = fmt.Sprintf("wire:%s:%s#%d", agent, wsLabel, idx+1)
			} else {
				agent = k.primary
				if agent == "" {
					agent = "unknown"
				}
				sid = fmt.Sprintf("wire:%s:pid-%d#%d", agent, k.pid, idx+1)
			}
			if opts.SessionID != "" && sid != opts.SessionID {
				continue
			}
			g := &effSessionGroup{
				sessionID: sid,
				agent:     agent,
				workspace: ws,
				synthetic: true,
			}
			for _, w := range chunk {
				ev := wireRowToTimelineEvent(w)
				g.events = append(g.events, ev)
			}
			out = append(out, g)
		}
	}
	return out
}

func wireRowToTimelineEvent(w effWireRow) timelineEvent {
	// wire_events.at_ms records request START; timelineEvent.AtMS is completion time.
	atMS := w.atMS
	var durMS int64
	if w.durationMS.Valid && w.durationMS.Int64 > 0 {
		durMS = w.durationMS.Int64
		atMS += durMS
	}
	ev := timelineEvent{
		AtMS:       atMS,
		DurationMS: durMS,
		HTTPStatus: w.httpStatus,
		Provider:   w.provider,
		Model:      w.model,
		HasWire:    true,
	}
	if w.ttftMS.Valid {
		ev.TTFTMS = w.ttftMS.Int64
	}
	return ev
}

// partitionSessionTimeline sweeps overlapping spans with priority retry > ttft > streaming > local_exec
// and classifies inter-event gaps into retry_ms (<= retryBackoffMaxMS after 429/5xx, same provider/model),
// idle_ms (> idleThresholdMS), or local_exec_ms.
func partitionSessionTimeline(events []timelineEvent, idleThresholdMS, retryBackoffMaxMS int64) timelinePartition {
	var out timelinePartition
	if len(events) == 0 {
		return out
	}
	if idleThresholdMS <= 0 {
		idleThresholdMS = DefaultIdleThresholdMS
	}
	if retryBackoffMaxMS <= 0 {
		retryBackoffMaxMS = DefaultRetryBackoffMaxMS
	}

	type boundedEvent struct {
		ev      timelineEvent
		startMS int64
		endMS   int64
	}

	bounded := make([]boundedEvent, 0, len(events))
	var spans []timelineSpan

	for _, ev := range events {
		startMS := evStartMS(ev)
		endMS := ev.AtMS
		bounded = append(bounded, boundedEvent{
			ev:      ev,
			startMS: startMS,
			endMS:   endMS,
		})

		if !ev.HasWire || ev.DurationMS <= 0 {
			continue
		}
		if ev.HTTPStatus >= 400 {
			spans = append(spans, timelineSpan{StartMS: startMS, EndMS: endMS, Bucket: spanBucketRetry})
			continue
		}
		if ev.TTFTMS > 0 {
			ttftDur := ev.TTFTMS
			if ttftDur > ev.DurationMS {
				ttftDur = ev.DurationMS
			}
			ttftEnd := startMS + ttftDur
			if ttftEnd > startMS {
				spans = append(spans, timelineSpan{StartMS: startMS, EndMS: ttftEnd, Bucket: spanBucketTTFT})
			}
			if endMS > ttftEnd {
				spans = append(spans, timelineSpan{StartMS: ttftEnd, EndMS: endMS, Bucket: spanBucketStreaming})
			}
		} else {
			out.MissingTTFTCount++
			if endMS > startMS {
				spans = append(spans, timelineSpan{StartMS: startMS, EndMS: endMS, Bucket: spanBucketStreaming})
			}
		}
	}

	sort.Slice(bounded, func(i, j int) bool {
		if bounded[i].startMS != bounded[j].startMS {
			return bounded[i].startMS < bounded[j].startMS
		}
		if bounded[i].endMS != bounded[j].endMS {
			return bounded[i].endMS < bounded[j].endMS
		}
		return bounded[i].ev.HTTPStatus > bounded[j].ev.HTTPStatus
	})

	out.FirstMS = bounded[0].startMS
	out.LastMS = bounded[0].endMS

	currEnd := bounded[0].endMS
	currLast := bounded[0].ev

	for i := 1; i < len(bounded); i++ {
		b := bounded[i]
		if b.endMS > out.LastMS {
			out.LastMS = b.endMS
		}
		if b.startMS > currEnd {
			gapMS := b.startMS - currEnd
			if gapMS > idleThresholdMS {
				out.IdleMS += gapMS
			} else if isRetryBackoffGap(currLast, b.ev, gapMS, retryBackoffMaxMS) {
				spans = append(spans, timelineSpan{StartMS: currEnd, EndMS: b.startMS, Bucket: spanBucketRetry})
			} else {
				spans = append(spans, timelineSpan{StartMS: currEnd, EndMS: b.startMS, Bucket: spanBucketLocalExec})
				out.LocalExecGaps = append(out.LocalExecGaps, timelineGap{StartMS: currEnd, EndMS: b.startMS})
			}
			currEnd = b.endMS
			currLast = b.ev
		} else if b.endMS >= currEnd {
			currEnd = b.endMS
			currLast = b.ev
		}
	}

	ttftMS, streamMS, retryMS, localMS := sweepTimelineSpans(spans)
	out.TTFTMS = ttftMS
	out.StreamingMS = streamMS
	out.RetryMS = retryMS
	out.LocalExecMS = localMS
	out.ActiveMS = ttftMS + streamMS + retryMS + localMS
	return out
}

func sweepTimelineSpans(spans []timelineSpan) (ttftMS, streamingMS, retryMS, localExecMS int64) {
	if len(spans) == 0 {
		return 0, 0, 0, 0
	}
	type sweepPoint struct {
		ts     int64
		bucket int
		delta  int
	}
	pts := make([]sweepPoint, 0, len(spans)*2)
	for _, s := range spans {
		if s.EndMS <= s.StartMS {
			continue
		}
		pts = append(pts,
			sweepPoint{ts: s.StartMS, bucket: s.Bucket, delta: 1},
			sweepPoint{ts: s.EndMS, bucket: s.Bucket, delta: -1},
		)
	}
	if len(pts) == 0 {
		return 0, 0, 0, 0
	}
	sort.Slice(pts, func(i, j int) bool {
		return pts[i].ts < pts[j].ts
	})

	var active [5]int
	prevTS := pts[0].ts
	i := 0
	for i < len(pts) {
		currTS := pts[i].ts
		if currTS > prevTS {
			dt := currTS - prevTS
			switch {
			case active[spanBucketRetry] > 0:
				retryMS += dt
			case active[spanBucketTTFT] > 0:
				ttftMS += dt
			case active[spanBucketStreaming] > 0:
				streamingMS += dt
			case active[spanBucketLocalExec] > 0:
				localExecMS += dt
			}
			prevTS = currTS
		}
		for i < len(pts) && pts[i].ts == currTS {
			active[pts[i].bucket] += pts[i].delta
			i++
		}
	}
	return ttftMS, streamingMS, retryMS, localExecMS
}

func isRetryBackoffGap(prev, next timelineEvent, gapMS, retryBackoffMaxMS int64) bool {
	if gapMS <= 0 || gapMS > retryBackoffMaxMS {
		return false
	}
	if prev.HTTPStatus != 429 && (prev.HTTPStatus < 500 || prev.HTTPStatus >= 600) {
		return false
	}
	if prev.Provider == "" || !strings.EqualFold(prev.Provider, next.Provider) {
		return false
	}
	if prev.Model != "" && next.Model != "" && !strings.EqualFold(prev.Model, next.Model) {
		return false
	}
	return true
}

func splitLocalExecWithResources(gaps []timelineGap, samples []ResourceSample, agent string) (computeMS, waitMS int64) {
	for _, g := range gaps {
		dur := g.EndMS - g.StartMS
		if dur <= 0 {
			continue
		}
		if gapIsCompute(g, samples, agent) {
			computeMS += dur
		} else {
			waitMS += dur
		}
	}
	return computeMS, waitMS
}

func gapIsCompute(g timelineGap, samples []ResourceSample, agent string) bool {
	var specific []ResourceSample
	var hostFallback []ResourceSample
	for _, s := range samples {
		if s.AtMS < g.StartMS || s.AtMS > g.EndMS {
			continue
		}
		switch s.Scope {
		case ResourceScopeJail:
			specific = append(specific, s)
		case ResourceScopeAgent:
			if agent == "" || strings.EqualFold(s.ScopeID, agent) {
				specific = append(specific, s)
			}
		case ResourceScopeHost:
			hostFallback = append(hostFallback, s)
		}
	}
	chosen := specific
	if len(chosen) == 0 {
		chosen = hostFallback
	}
	for _, s := range chosen {
		if s.CPUPct >= 50.0 || (s.GPUUtilPct != nil && *s.GPUUtilPct >= 25.0) {
			return true
		}
	}
	return false
}

func evStartMS(ev timelineEvent) int64 {
	if ev.HasWire && ev.DurationMS > 0 {
		return max64(0, ev.AtMS-ev.DurationMS)
	}
	return ev.AtMS
}

func effectiveFactProvider(wireProvider string, bedrock int, otherProvider, harness string) string {
	if wireProvider != "" {
		return wireProvider
	}
	if bedrock == 1 {
		return "bedrock"
	}
	if otherProvider != "" && otherProvider != "?" {
		return otherProvider
	}
	if harness == "claude" && bedrock == 0 {
		return "anthropic"
	}
	return ""
}

func countUndatedFacts(ctx context.Context, db *sql.DB, opts SessionTimeBreakdownOptions) (int, error) {
	conds := []string{"f.at_ms IS NULL"}
	var args []any
	if opts.Agent != "" {
		conds = append(conds, "lower(f.harness) = lower(?)")
		args = append(args, opts.Agent)
	}
	if opts.SessionID != "" {
		conds = append(conds, "r.session_id = ?")
		args = append(args, opts.SessionID)
	}
	q := `SELECT count(*) FROM facts f JOIN runs r ON r.id = f.run_id WHERE ` + strings.Join(conds, " AND ")
	var n int
	if err := db.QueryRowContext(ctx, q, args...).Scan(&n); err != nil {
		return 0, err
	}
	return n, nil
}

func loadEfficiencyFacts(ctx context.Context, db *sql.DB, opts SessionTimeBreakdownOptions, hasWireTable bool) ([]effFactRow, error) {
	conds := []string{"f.at_ms IS NOT NULL"}
	var args []any
	if opts.SinceMS > 0 {
		conds = append(conds, "f.at_ms >= ?")
		args = append(args, opts.SinceMS)
	}
	if opts.UntilMS > 0 {
		conds = append(conds, "f.at_ms < ?")
		args = append(args, opts.UntilMS)
	}
	if opts.Agent != "" {
		conds = append(conds, "lower(f.harness) = lower(?)")
		args = append(args, opts.Agent)
	}
	if opts.SessionID != "" {
		conds = append(conds, "r.session_id = ?")
		args = append(args, opts.SessionID)
	}

	var q string
	if hasWireTable {
		// Bound the join, not the WHERE clause: a fact with an out-of-window
		// match still belongs in the coverage denominator.
		join := "w.matched_fact_id = f.id"
		var joinArgs []any
		if opts.SinceMS > 0 {
			join += " AND w.at_ms >= ?"
			joinArgs = append(joinArgs, opts.SinceMS)
		}
		if opts.UntilMS > 0 {
			join += " AND w.at_ms < ?"
			joinArgs = append(joinArgs, opts.UntilMS)
		}
		args = append(joinArgs, args...)
		q = `SELECT
  f.id, f.harness, r.session_id, r.workspace, f.at_ms,
  f.model, f.bedrock, f.other_provider,
  COALESCE(w.event_id, ''), COALESCE(w.at_ms, 0), COALESCE(w.provider, ''), COALESCE(w.model, ''),
  w.ttft_ms, w.duration_ms, COALESCE(w.http_status, 0)
FROM facts f
JOIN runs r ON r.id = f.run_id
LEFT JOIN wire_events w ON ` + join + `
WHERE ` + strings.Join(conds, " AND ") + `
ORDER BY f.at_ms ASC, f.id ASC, w.at_ms ASC, w.event_id ASC`
	} else {
		q = `SELECT
  f.id, f.harness, r.session_id, r.workspace, f.at_ms,
  f.model, f.bedrock, f.other_provider
FROM facts f
JOIN runs r ON r.id = f.run_id
WHERE ` + strings.Join(conds, " AND ") + `
ORDER BY f.at_ms ASC, f.id ASC`
	}

	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []effFactRow
	for rows.Next() {
		var r effFactRow
		if hasWireTable {
			if err := rows.Scan(
				&r.factID, &r.harness, &r.sessionID, &r.workspace, &r.atMS,
				&r.model, &r.bedrock, &r.otherProvider,
				&r.wireEventID, &r.wireAtMS, &r.wireProvider, &r.wireModel,
				&r.ttftMS, &r.durationMS, &r.httpStatus,
			); err != nil {
				return nil, err
			}
		} else {
			if err := rows.Scan(
				&r.factID, &r.harness, &r.sessionID, &r.workspace, &r.atMS,
				&r.model, &r.bedrock, &r.otherProvider,
			); err != nil {
				return nil, err
			}
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func loadUnmatchedWireEvents(ctx context.Context, db *sql.DB, sinceMS, untilMS int64) ([]effWireRow, error) {
	conds := []string{"matched_fact_id IS NULL"}
	var args []any
	if sinceMS > 0 {
		conds = append(conds, "at_ms >= ?")
		args = append(args, sinceMS)
	}
	if untilMS > 0 {
		conds = append(conds, "at_ms < ?")
		args = append(args, untilMS)
	}
	q := `SELECT
  event_id, at_ms, provider, model, ttft_ms, duration_ms, http_status,
  pid, comm, agent, cwd
FROM wire_events
WHERE ` + strings.Join(conds, " AND ") + `
ORDER BY at_ms ASC, event_id ASC`

	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		if isMissingTableErr(err, "wire_events") {
			return nil, nil
		}
		return nil, err
	}
	defer rows.Close()

	var out []effWireRow
	for rows.Next() {
		var r effWireRow
		if err := rows.Scan(
			&r.eventID, &r.atMS, &r.provider, &r.model, &r.ttftMS, &r.durationMS, &r.httpStatus,
			&r.pid, &r.comm, &r.agent, &r.cwd,
		); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func ptrFloat64(v float64) *float64 {
	return &v
}

func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func abs64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}
