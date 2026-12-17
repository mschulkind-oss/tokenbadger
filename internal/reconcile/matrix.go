package reconcile

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
)

// SourceCode identifies one of the five canonical telemetry/billing sources.
type SourceCode string

const (
	SourceProvider SourceCode = "P"
	SourceSession  SourceCode = "S"
	SourceTracker  SourceCode = "T"
	SourceWire     SourceCode = "W"
	SourceQuota    SourceCode = "Q"
)

var canonicalSourceOrder = []SourceCode{
	SourceProvider,
	SourceSession,
	SourceTracker,
	SourceWire,
	SourceQuota,
}

func sourceOrderIndex(code SourceCode) int {
	for i, c := range canonicalSourceOrder {
		if c == code {
			return i
		}
	}
	return len(canonicalSourceOrder)
}

// SourceMeta describes a canonical reconciliation source code.
type SourceMeta struct {
	Code        SourceCode `json:"code"`
	Label       string     `json:"label"`
	Description string     `json:"description"`
}

// SourceCatalog returns the five canonical source definitions in display order.
func SourceCatalog() []SourceMeta {
	return []SourceMeta{
		{
			Code:        SourceProvider,
			Label:       "Provider Management / Billing API",
			Description: "Authoritative provider-side API usage or billing export (e.g., OpenRouter Management API, AWS CUR2/CE).",
		},
		{
			Code:        SourceSession,
			Label:       "Local Agent Session Transcripts",
			Description: "Offline agent transcript and session stores scanned from disk (Pi, Codex, Claude Code, Antigravity brains).",
		},
		{
			Code:        SourceTracker,
			Label:       "TokenBadger Live Activity / Ledger",
			Description: "TokenBadger SQLite facts ledger and live activity pipeline.",
		},
		{
			Code:        SourceWire,
			Label:       "Yeet Wire Proxy Capture",
			Description: "HTTP/SSE wire-level usage capture emitted by yeet-tap.",
		},
		{
			Code:        SourceQuota,
			Label:       "Quota & Statusline Telemetry",
			Description: "Probed quota snapshots, edge transitions, and AGY statusline token captures.",
		},
	}
}

// ProviderProfile defines the expected reconciliation sources for a provider.
type ProviderProfile struct {
	Provider       string       `json:"provider"`
	Setup          string       `json:"setup"`
	Sources        []SourceCode `json:"sources"`
	PrimaryJoinKey string       `json:"primary_join_key"`
	Notes          string       `json:"notes,omitempty"`
}

// DefaultProviderProfiles returns the canonical profiles across personal and work setups.
func DefaultProviderProfiles() []ProviderProfile {
	return []ProviderProfile{
		{
			Provider:       "openrouter",
			Setup:          "personal",
			Sources:        []SourceCode{SourceProvider, SourceSession, SourceTracker, SourceWire},
			PrimaryJoinKey: "request_id",
			Notes:          "Joined by OpenRouter generation/request ID across Management API, local sessions, ledger facts, and yeet wire capture.",
		},
		{
			Provider:       "antigravity",
			Setup:          "personal",
			Sources:        []SourceCode{SourceSession, SourceTracker, SourceWire, SourceQuota},
			PrimaryJoinKey: "request_step",
			Notes:          "Joined per request (conversation_id:step:N) across Antigravity brain transcripts (S), ledger SQLite antigravity facts (T), and Go crypto/tls wire capture (W); Q is coarse quota-edge telemetry without a per-request join key.",
		},
		{
			Provider:       "openai-codex",
			Setup:          "personal",
			Sources:        []SourceCode{SourceSession, SourceTracker, SourceWire, SourceQuota},
			PrimaryJoinKey: "session_day",
			Notes:          "Joined by Codex session_id / UTC day across Codex local transcripts (S), ledger facts (T), wire capture (W), and Codex quota snapshots (Q).",
		},
		{
			Provider:       "claude",
			Setup:          "work",
			Sources:        []SourceCode{SourceSession, SourceTracker, SourceWire, SourceQuota},
			PrimaryJoinKey: "session_id",
			Notes:          "Work setup profile for Claude Code / Claude plan channels.",
		},
		{
			Provider:       "bedrock",
			Setup:          "work",
			Sources:        []SourceCode{SourceProvider, SourceSession, SourceTracker, SourceWire},
			PrimaryJoinKey: "request_id",
			Notes:          "Work setup profile for AWS Bedrock (CUR2/CE provider billing vs local/ledger/wire).",
		},
		{
			Provider:       "github-copilot",
			Setup:          "work",
			Sources:        []SourceCode{SourceProvider, SourceSession, SourceTracker, SourceQuota},
			PrimaryJoinKey: "session_day",
			Notes:          "Work setup profile for GitHub Copilot metered/plan usage.",
		},
	}
}

// LookupProviderProfile returns the canonical profile for a provider name.
func LookupProviderProfile(provider string) (ProviderProfile, bool) {
	norm := strings.ToLower(strings.TrimSpace(provider))
	switch norm {
	case "agy":
		norm = "antigravity"
	case "codex":
		norm = "openai-codex"
	case "copilot":
		norm = "github-copilot"
	}
	for _, p := range DefaultProviderProfiles() {
		if p.Provider == norm {
			return p, true
		}
	}
	return ProviderProfile{}, false
}

// MatrixRecord is a single joinable unit emitted by a source dataset.
type MatrixRecord struct {
	ID        string    `json:"id"`
	Timestamp time.Time `json:"timestamp"`
}

// SourceDataset holds all records (or unavailability reason) for one source.
type SourceDataset struct {
	Code        SourceCode     `json:"code"`
	Available   bool           `json:"available"`
	Unavailable string         `json:"unavailable,omitempty"`
	JoinKey     string         `json:"join_key,omitempty"`
	Records     []MatrixRecord `json:"records,omitempty"`
}

// ProviderMatrixInput is the input to BuildProviderMatrix.
type ProviderMatrixInput struct {
	Provider   string          `json:"provider"`
	Sources    []SourceDataset `json:"sources"`
	GoodSince  *time.Time      `json:"good_since,omitempty"`
	GoodUntil  *time.Time      `json:"good_until,omitempty"`
	GoodReason string          `json:"good_reason,omitempty"`
}

// MatrixWindow selects between the overlap window and all-time totals.
type MatrixWindow string

const (
	MatrixWindowOverlap MatrixWindow = "overlap"
	MatrixWindowAllTime MatrixWindow = "all_time"
)

// MatrixCell represents one directed comparison from row source to col source.
type MatrixCell struct {
	Row       SourceCode `json:"row"`
	Col       SourceCode `json:"col"`
	Diagonal  bool       `json:"diagonal,omitempty"`
	Available bool       `json:"available"`
	RowTotal  int        `json:"row_total"`
	Matched   int        `json:"matched"`
	Unmatched int        `json:"unmatched"`
	ErrorPct  float64    `json:"error_pct"`
	Reason    string     `json:"reason,omitempty"`
}

// MatrixView holds the asymmetric error matrix for a specific time window.
type MatrixView struct {
	Window   MatrixWindow       `json:"window"`
	Sources  []SourceCode       `json:"sources"`
	RowTotal map[SourceCode]int `json:"row_total"`
	Cells    []MatrixCell       `json:"cells"`
}

// Cell returns the MatrixCell for (row, col).
func (v MatrixView) Cell(row, col SourceCode) MatrixCell {
	for _, c := range v.Cells {
		if c.Row == row && c.Col == col {
			return c
		}
	}
	return MatrixCell{Row: row, Col: col}
}

// SourceSummary summarizes a source's availability, time bounds, and counts.
type SourceSummary struct {
	Code         SourceCode `json:"code"`
	Label        string     `json:"label"`
	Available    bool       `json:"available"`
	Unavailable  string     `json:"unavailable,omitempty"`
	JoinKey      string     `json:"join_key,omitempty"`
	AllTimeTotal int        `json:"all_time_total"`
	OverlapTotal int        `json:"overlap_total"`
	MinTimestamp *time.Time `json:"min_timestamp,omitempty"`
	MaxTimestamp *time.Time `json:"max_timestamp,omitempty"`
}

// GoodPeriod records the fair comparison window and why records outside it were excluded.
type GoodPeriod struct {
	Start         time.Time          `json:"start,omitempty"`
	End           time.Time          `json:"end,omitempty"`
	StartReason   string             `json:"start_reason,omitempty"`
	EndReason     string             `json:"end_reason,omitempty"`
	Reasons       []string           `json:"reasons,omitempty"`
	ExcludedCount map[SourceCode]int `json:"excluded_count,omitempty"`
}

// ProviderMatrix is the complete standardized reconciliation artifact for one provider.
type ProviderMatrix struct {
	Provider     string          `json:"provider"`
	Setup        string          `json:"setup,omitempty"`
	Sources      []SourceSummary `json:"sources"`
	GoodPeriod   GoodPeriod      `json:"good_period"`
	OverlapStart time.Time       `json:"overlap_start,omitempty"`
	OverlapEnd   time.Time       `json:"overlap_end,omitempty"`
	AllTime      MatrixView      `json:"all_time"`
	Overlap      MatrixView      `json:"overlap"`
	DigestSHA256 string          `json:"digest_sha256"`
}

// BuildProviderMatrix computes the asymmetric AllTime and Overlap reconciliation matrices.
func BuildProviderMatrix(input ProviderMatrixInput) ProviderMatrix {
	profile, hasProfile := LookupProviderProfile(input.Provider)
	providerName := strings.TrimSpace(input.Provider)
	setup := ""
	if hasProfile {
		providerName = profile.Provider
		setup = profile.Setup
	}

	dsByCode := make(map[SourceCode]SourceDataset, len(input.Sources))
	for _, ds := range input.Sources {
		dsByCode[ds.Code] = ds
	}
	if len(dsByCode) == 0 && hasProfile {
		for _, code := range profile.Sources {
			dsByCode[code] = SourceDataset{
				Code:        code,
				Available:   false,
				Unavailable: "source not supplied",
				JoinKey:     profile.PrimaryJoinKey,
			}
		}
	}

	codes := make([]SourceCode, 0, len(dsByCode))
	for code := range dsByCode {
		codes = append(codes, code)
	}
	slices.SortFunc(codes, func(a, b SourceCode) int {
		return sourceOrderIndex(a) - sourceOrderIndex(b)
	})

	metaMap := make(map[SourceCode]SourceMeta, len(canonicalSourceOrder))
	for _, m := range SourceCatalog() {
		metaMap[m.Code] = m
	}

	// Deduplicate IDs per source and track earliest/latest timestamps per source.
	allTimeSets := make(map[SourceCode]map[string]time.Time, len(codes))
	minBySource := make(map[SourceCode]time.Time, len(codes))
	maxBySource := make(map[SourceCode]time.Time, len(codes))

	var overlapStart time.Time
	var overlapEnd time.Time
	var startSources []SourceCode
	var endSources []SourceCode
	haveOverlapBounds := false

	for _, code := range codes {
		ds := dsByCode[code]
		if !ds.Available {
			continue
		}
		idSet := make(map[string]time.Time, len(ds.Records))
		var sMin, sMax time.Time
		hasTS := false
		for _, rec := range ds.Records {
			id := strings.TrimSpace(rec.ID)
			if id == "" {
				continue
			}
			ts := rec.Timestamp.UTC()
			if prev, exists := idSet[id]; !exists || (!ts.IsZero() && (prev.IsZero() || ts.Before(prev))) {
				idSet[id] = ts
			}
			if !ts.IsZero() {
				if !hasTS {
					sMin, sMax = ts, ts
					hasTS = true
				} else {
					if ts.Before(sMin) {
						sMin = ts
					}
					if ts.After(sMax) {
						sMax = ts
					}
				}
			}
		}
		allTimeSets[code] = idSet
		if hasTS {
			minBySource[code] = sMin
			maxBySource[code] = sMax
			if !haveOverlapBounds {
				overlapStart = sMin
				overlapEnd = sMax
				startSources = []SourceCode{code}
				endSources = []SourceCode{code}
				haveOverlapBounds = true
			} else {
				if sMin.After(overlapStart) {
					overlapStart = sMin
					startSources = []SourceCode{code}
				} else if sMin.Equal(overlapStart) {
					startSources = append(startSources, code)
				}
				if sMax.Before(overlapEnd) {
					overlapEnd = sMax
					endSources = []SourceCode{code}
				} else if sMax.Equal(overlapEnd) {
					endSources = append(endSources, code)
				}
			}
		}
	}

	var startReason, endReason string
	var reasons []string
	if haveOverlapBounds {
		startReason = fmt.Sprintf("bounded by %s earliest record (%s)", joinSourceCodes(startSources), overlapStart.UTC().Format(time.RFC3339))
		endReason = fmt.Sprintf("bounded by %s latest record (%s)", joinSourceCodes(endSources), overlapEnd.UTC().Format(time.RFC3339))
	}

	if input.GoodSince != nil && !input.GoodSince.IsZero() {
		since := input.GoodSince.UTC()
		if !haveOverlapBounds || since.After(overlapStart) {
			overlapStart = since
			if strings.TrimSpace(input.GoodReason) != "" {
				startReason = fmt.Sprintf("explicit good-period start (%s: %s)", since.Format(time.RFC3339), strings.TrimSpace(input.GoodReason))
			} else {
				startReason = fmt.Sprintf("explicit good-period start (%s)", since.Format(time.RFC3339))
			}
			if !haveOverlapBounds {
				haveOverlapBounds = true
			}
		}
	}
	if input.GoodUntil != nil && !input.GoodUntil.IsZero() {
		until := input.GoodUntil.UTC()
		if !haveOverlapBounds || until.Before(overlapEnd) || overlapEnd.IsZero() {
			overlapEnd = until
			if strings.TrimSpace(input.GoodReason) != "" {
				endReason = fmt.Sprintf("explicit good-period end (%s: %s)", until.Format(time.RFC3339), strings.TrimSpace(input.GoodReason))
			} else {
				endReason = fmt.Sprintf("explicit good-period end (%s)", until.Format(time.RFC3339))
			}
			haveOverlapBounds = true
		}
	}

	emptyGoodPeriod := false
	if !haveOverlapBounds {
		emptyGoodPeriod = true
		reasons = append(reasons, "no timestamped records across available sources")
	} else if !overlapEnd.IsZero() && !overlapStart.IsZero() && overlapEnd.Before(overlapStart) {
		emptyGoodPeriod = true
		reasons = append(reasons, "no overlapping good period across available sources")
	}

	overlapSets := make(map[SourceCode]map[string]time.Time, len(codes))
	for _, code := range codes {
		ds := dsByCode[code]
		if !ds.Available {
			continue
		}
		ovSet := make(map[string]time.Time, len(ds.Records))
		if !emptyGoodPeriod {
			for _, rec := range ds.Records {
				id := strings.TrimSpace(rec.ID)
				if id == "" || rec.Timestamp.IsZero() {
					continue
				}
				ts := rec.Timestamp.UTC()
				if !overlapStart.IsZero() && ts.Before(overlapStart) {
					continue
				}
				if !overlapEnd.IsZero() && ts.After(overlapEnd) {
					continue
				}
				if prev, ok := ovSet[id]; !ok || ts.Before(prev) {
					ovSet[id] = ts
				}
			}
		}
		overlapSets[code] = ovSet
	}

	excludedCount := make(map[SourceCode]int, len(codes))
	summaries := make([]SourceSummary, 0, len(codes))
	for _, code := range codes {
		ds := dsByCode[code]
		meta := metaMap[code]
		summary := SourceSummary{
			Code:        code,
			Label:       meta.Label,
			Available:   ds.Available,
			Unavailable: ds.Unavailable,
			JoinKey:     ds.JoinKey,
		}
		if ds.Available {
			summary.AllTimeTotal = len(allTimeSets[code])
			summary.OverlapTotal = len(overlapSets[code])
			excludedCount[code] = summary.AllTimeTotal - summary.OverlapTotal
			if minTS, ok := minBySource[code]; ok {
				t := minTS
				summary.MinTimestamp = &t
			}
			if maxTS, ok := maxBySource[code]; ok {
				t := maxTS
				summary.MaxTimestamp = &t
			}
		}
		summaries = append(summaries, summary)
	}

	goodPeriod := GoodPeriod{
		Start:         overlapStart,
		End:           overlapEnd,
		StartReason:   startReason,
		EndReason:     endReason,
		Reasons:       reasons,
		ExcludedCount: excludedCount,
	}

	out := ProviderMatrix{
		Provider:     providerName,
		Setup:        setup,
		Sources:      summaries,
		GoodPeriod:   goodPeriod,
		OverlapStart: overlapStart,
		OverlapEnd:   overlapEnd,
		AllTime:      buildMatrixView(MatrixWindowAllTime, codes, dsByCode, allTimeSets),
		Overlap:      buildMatrixView(MatrixWindowOverlap, codes, dsByCode, overlapSets),
	}
	out.DigestSHA256 = computeMatrixDigest(out)
	return out
}

func buildMatrixView(window MatrixWindow, codes []SourceCode, dsByCode map[SourceCode]SourceDataset, sets map[SourceCode]map[string]time.Time) MatrixView {
	rowTotals := make(map[SourceCode]int, len(codes))
	for _, code := range codes {
		if dsByCode[code].Available {
			rowTotals[code] = len(sets[code])
		} else {
			rowTotals[code] = 0
		}
	}

	cells := make([]MatrixCell, 0, len(codes)*len(codes))
	for _, row := range codes {
		rowDS := dsByCode[row]
		rowSet := sets[row]
		rowTotal := rowTotals[row]

		for _, col := range codes {
			colDS := dsByCode[col]
			if row == col {
				cells = append(cells, MatrixCell{
					Row:       row,
					Col:       col,
					Diagonal:  true,
					Available: rowDS.Available,
					RowTotal:  rowTotal,
				})
				continue
			}

			if !rowDS.Available || !colDS.Available {
				reasons := make([]string, 0, 2)
				if !rowDS.Available {
					reasons = append(reasons, fmt.Sprintf("%s unavailable: %s", row, nonEmptyReason(rowDS.Unavailable)))
				}
				if !colDS.Available {
					reasons = append(reasons, fmt.Sprintf("%s unavailable: %s", col, nonEmptyReason(colDS.Unavailable)))
				}
				cells = append(cells, MatrixCell{
					Row:       row,
					Col:       col,
					Available: false,
					RowTotal:  rowTotal,
					Reason:    strings.Join(reasons, "; "),
				})
				continue
			}

			colSet := sets[col]
			matched := 0
			for id := range rowSet {
				if _, ok := colSet[id]; ok {
					matched++
				}
			}
			unmatched := rowTotal - matched
			errorPct := 0.0
			if rowTotal > 0 {
				errorPct = math.Round((float64(unmatched)/float64(rowTotal))*10000) / 100
			}
			cells = append(cells, MatrixCell{
				Row:       row,
				Col:       col,
				Available: true,
				RowTotal:  rowTotal,
				Matched:   matched,
				Unmatched: unmatched,
				ErrorPct:  errorPct,
			})
		}
	}

	return MatrixView{
		Window:   window,
		Sources:  slices.Clone(codes),
		RowTotal: rowTotals,
		Cells:    cells,
	}
}

func nonEmptyReason(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "not configured"
	}
	return s
}

func computeMatrixDigest(m ProviderMatrix) string {
	m.DigestSHA256 = ""
	raw, err := json.Marshal(m)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// RenderMatrixTable formats a ProviderMatrix window as an asymmetric error table with source key.
func RenderMatrixTable(m ProviderMatrix, window MatrixWindow) string {
	view := m.Overlap
	if window == MatrixWindowAllTime {
		view = m.AllTime
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Provider: %s", m.Provider)
	if m.Setup != "" {
		fmt.Fprintf(&b, " [%s]", m.Setup)
	}
	fmt.Fprintf(&b, " (%s)\n", view.Window)
	if view.Window == MatrixWindowOverlap {
		gp := m.GoodPeriod
		if !gp.Start.IsZero() && !gp.End.IsZero() && !gp.End.Before(gp.Start) {
			fmt.Fprintf(&b, "Good Period: %s .. %s\n", gp.Start.UTC().Format(time.RFC3339), gp.End.UTC().Format(time.RFC3339))
		} else {
			fmt.Fprintf(&b, "Good Period: none (no overlapping window)\n")
		}
		var why []string
		if gp.StartReason != "" {
			why = append(why, gp.StartReason)
		}
		if gp.EndReason != "" {
			why = append(why, gp.EndReason)
		}
		why = append(why, gp.Reasons...)
		if len(why) > 0 {
			fmt.Fprintf(&b, "Why: %s\n", strings.Join(why, "; "))
		}
	}

	cols := view.Sources
	headers := make([]string, 0, len(cols)+2)
	headers = append(headers, "Row \\ Col", "Total")
	for _, c := range cols {
		headers = append(headers, string(c))
	}

	rows := make([][]string, 0, len(cols))
	for _, r := range cols {
		line := make([]string, 0, len(cols)+2)
		rowSum, hasSummary := findSourceSummary(m.Sources, r)
		if hasSummary && !rowSum.Available {
			line = append(line, string(r), "n/a")
		} else {
			line = append(line, string(r), fmt.Sprintf("%d", view.RowTotal[r]))
		}
		for _, c := range cols {
			cell := view.Cell(r, c)
			switch {
			case cell.Diagonal:
				line = append(line, "—")
			case !cell.Available:
				line = append(line, "n/a")
			default:
				line = append(line, fmt.Sprintf("%d (%.2f%%)", cell.Unmatched, cell.ErrorPct))
			}
		}
		rows = append(rows, line)
	}

	widths := make([]int, len(headers))
	for i, h := range headers {
		widths[i] = len([]rune(h))
	}
	for _, r := range rows {
		for i, cell := range r {
			if w := len([]rune(cell)); w > widths[i] {
				widths[i] = w
			}
		}
	}

	writeRow := func(cells []string) {
		for i, cell := range cells {
			if i > 0 {
				b.WriteString(" | ")
			}
			b.WriteString(padRight(cell, widths[i]))
		}
		b.WriteByte('\n')
	}

	writeRow(headers)
	for i, w := range widths {
		if i > 0 {
			b.WriteString("-+-")
		}
		b.WriteString(strings.Repeat("-", w))
	}
	b.WriteByte('\n')
	for _, r := range rows {
		writeRow(r)
	}

	b.WriteString("\nKey:\n")
	for _, meta := range SourceCatalog() {
		status := "not in provider profile"
		if sum, ok := findSourceSummary(m.Sources, meta.Code); ok {
			if sum.Available {
				excl := m.GoodPeriod.ExcludedCount[meta.Code]
				status = fmt.Sprintf("available (join=%s, overlap=%d, all_time=%d, excluded=%d)", nonEmptyJoin(sum.JoinKey), sum.OverlapTotal, sum.AllTimeTotal, excl)
			} else {
				status = fmt.Sprintf("unavailable (%s)", nonEmptyReason(sum.Unavailable))
			}
		}
		fmt.Fprintf(&b, "  %s = %s — %s\n", meta.Code, meta.Label, status)
	}
	if m.DigestSHA256 != "" {
		fmt.Fprintf(&b, "Digest: %s\n", m.DigestSHA256)
	}
	return b.String()
}

func findSourceSummary(summaries []SourceSummary, code SourceCode) (SourceSummary, bool) {
	for _, s := range summaries {
		if s.Code == code {
			return s, true
		}
	}
	return SourceSummary{}, false
}

func joinSourceCodes(codes []SourceCode) string {
	parts := make([]string, len(codes))
	for i, c := range codes {
		parts[i] = string(c)
	}
	return strings.Join(parts, "+")
}

func nonEmptyJoin(j string) string {
	if strings.TrimSpace(j) == "" {
		return "n/a"
	}
	return j
}

func padRight(s string, width int) string {
	n := len([]rune(s))
	if n >= width {
		return s
	}
	return s + strings.Repeat(" ", width-n)
}
