package agy

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/config"
)

const (
	// ChartVersion is the native Sidescope chart payload version emitted by `agy series`.
	ChartVersion = "sidescope-chart-v1"

	metricUncachedMtok = "uncached_mtok"
	metricAllMtok      = "all_mtok"
	metricOutputMtok   = "output_mtok"
)

// ChartPayload matches the sidescope-chart-v1 JSON contract.
type ChartPayload struct {
	Version         string                 `json:"version"`
	GeneratedAt     string                 `json:"generated_at"`
	ObservedThrough *string                `json:"observed_through"`
	Revision        string                 `json:"revision"`
	Range           ChartRange             `json:"range"`
	Intervals       []ChartInterval        `json:"intervals"`
	Metrics         map[string]ChartMetric `json:"metrics"`
	Series          []ChartSeries          `json:"series"`
	Notices         []string               `json:"notices"`
}

type ChartRange struct {
	Start    string `json:"start"`
	End      string `json:"end"`
	Timezone string `json:"timezone"`
}

type ChartInterval struct {
	Start string `json:"start"`
	End   string `json:"end"`
}

type ChartMetric struct {
	Label               string `json:"label"`
	Unit                string `json:"unit"`
	Quantity            string `json:"quantity"`
	Estimate            bool   `json:"estimate"`
	UnknownContribution string `json:"unknown_contribution"`
}

type ChartSeries struct {
	ID         string                       `json:"id"`
	Dimensions map[string]string            `json:"dimensions"`
	Metrics    map[string]ChartSeriesValues `json:"metrics"`
}

type ChartSeriesValues struct {
	Values  []string `json:"values"`
	Quality []string `json:"quality"`
}

// BrainDir identifies one deduplicated Antigravity brain directory and its workspace owner.
type BrainDir struct {
	WorkspaceKey string // canonical workspace path, or "host" for $HOME/.gemini
	Label        string // display project name (disambiguated when basenames collide)
	Path         string // canonical path to .../brain
}

// SeriesOptions configures `BuildSeries`.
type SeriesOptions struct {
	From        time.Time
	To          time.Time
	Location    *time.Location
	Timezone    string
	Now         time.Time
	ProfilePath string
	BrainDirs   []BrainDir // optional; when nil, DiscoverBrainDirs(ProfilePath) is used
}

type dayInterval struct {
	Start time.Time
	End   time.Time
}

type bucketTotals struct {
	input     int64
	cacheRead int64
	output    int64
}

type projectTotals struct {
	id            string
	label         string
	buckets       []bucketTotals
	totalUncached int64
	seenConv      map[string]bool
}

type transcriptTokenLine struct {
	CreatedAt       string `json:"created_at"`
	InputTokens     int64  `json:"input_tokens"`
	CacheReadTokens int64  `json:"cache_read_tokens"`
	OutputTokens    int64  `json:"output_tokens"`
}

// BuildSeries scans Antigravity brain transcripts in [From, To) and returns a
// sidescope-chart-v1 payload grouped by workspace project and local calendar day.
func BuildSeries(opts SeriesOptions) (ChartPayload, error) {
	if !opts.To.After(opts.From) {
		return ChartPayload{}, errors.New("to must be after from")
	}
	loc := opts.Location
	if loc == nil {
		loc = time.UTC
	}
	tzName := opts.Timezone
	if tzName == "" {
		tzName = loc.String()
	}
	now := opts.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}

	dirs := opts.BrainDirs
	if dirs == nil {
		var err error
		dirs, err = DiscoverBrainDirs(opts.ProfilePath)
		if err != nil {
			return ChartPayload{}, err
		}
	}

	intervals := buildDayIntervals(opts.From, opts.To, loc)
	byProject := map[string]*projectTotals{}
	for _, bd := range dirs {
		pt, ok := byProject[bd.WorkspaceKey]
		if !ok {
			pt = &projectTotals{
				id:       bd.WorkspaceKey,
				label:    bd.Label,
				buckets:  make([]bucketTotals, len(intervals)),
				seenConv: map[string]bool{},
			}
			byProject[bd.WorkspaceKey] = pt
		}
		if err := scanBrainDir(bd.Path, opts.From, opts.To, intervals, pt, pt.seenConv); err != nil {
			return ChartPayload{}, err
		}
	}

	var active []*projectTotals
	for _, pt := range byProject {
		if hasAnyTokens(pt.buckets) {
			active = append(active, pt)
		}
	}
	sort.Slice(active, func(i, j int) bool {
		if active[i].totalUncached != active[j].totalUncached {
			return active[i].totalUncached > active[j].totalUncached
		}
		if active[i].label != active[j].label {
			return active[i].label < active[j].label
		}
		return active[i].id < active[j].id
	})

	chartIntervals := make([]ChartInterval, len(intervals))
	for i, iv := range intervals {
		chartIntervals[i] = ChartInterval{
			Start: iv.Start.UTC().Format(time.RFC3339),
			End:   iv.End.UTC().Format(time.RFC3339),
		}
	}

	seriesOut := make([]ChartSeries, 0, len(active))
	for _, pt := range active {
		uncachedVals := make([]string, len(intervals))
		allVals := make([]string, len(intervals))
		outputVals := make([]string, len(intervals))
		quals := make([]string, len(intervals))
		for i, b := range pt.buckets {
			uncachedVals[i] = formatMtok(b.input + b.output)
			allVals[i] = formatMtok(b.input + b.cacheRead + b.output)
			outputVals[i] = formatMtok(b.output)
			quals[i] = "complete"
		}
		seriesOut = append(seriesOut, ChartSeries{
			ID:         pt.id,
			Dimensions: map[string]string{"project": pt.label},
			Metrics: map[string]ChartSeriesValues{
				metricUncachedMtok: {Values: uncachedVals, Quality: append([]string(nil), quals...)},
				metricAllMtok:      {Values: allVals, Quality: append([]string(nil), quals...)},
				metricOutputMtok:   {Values: outputVals, Quality: quals},
			},
		})
	}

	observedThrough := opts.To.UTC().Format(time.RFC3339)
	return ChartPayload{
		Version:         ChartVersion,
		GeneratedAt:     now.UTC().Format(time.RFC3339),
		ObservedThrough: &observedThrough,
		Revision:        "agy-" + strconv.FormatInt(now.Unix(), 10),
		Range: ChartRange{
			Start:    chartIntervals[0].Start,
			End:      chartIntervals[len(chartIntervals)-1].End,
			Timezone: tzName,
		},
		Intervals: chartIntervals,
		Metrics: map[string]ChartMetric{
			metricUncachedMtok: {
				Label:               "AGY tokens (in + out)",
				Unit:                "Mtok",
				Quantity:            "interval_total",
				Estimate:            false,
				UnknownContribution: "nonnegative",
			},
			metricAllMtok: {
				Label:               "AGY all tokens (in + cache + out)",
				Unit:                "Mtok",
				Quantity:            "interval_total",
				Estimate:            false,
				UnknownContribution: "nonnegative",
			},
			metricOutputMtok: {
				Label:               "AGY output tokens",
				Unit:                "Mtok",
				Quantity:            "interval_total",
				Estimate:            false,
				UnknownContribution: "nonnegative",
			},
		},
		Series: seriesOut,
		Notices: []string{
			"Observed token counts from Antigravity (agy) brain transcripts; deduplicated across symlinked workspace paths.",
		},
	}, nil
}

func formatMtok(tokens int64) string {
	return fmt.Sprintf("%.3f", float64(tokens)/1_000_000.0)
}

func hasAnyTokens(buckets []bucketTotals) bool {
	for _, b := range buckets {
		if b.input != 0 || b.cacheRead != 0 || b.output != 0 {
			return true
		}
	}
	return false
}

func buildDayIntervals(from, to time.Time, loc *time.Location) []dayInterval {
	localFrom := from.In(loc)
	cur := time.Date(localFrom.Year(), localFrom.Month(), localFrom.Day(), 0, 0, 0, 0, loc)
	var out []dayInterval
	for cur.Before(to) || len(out) == 0 {
		next := time.Date(cur.Year(), cur.Month(), cur.Day()+1, 0, 0, 0, 0, loc)
		start := cur
		if start.Before(from) {
			start = from
		}
		end := next
		if end.After(to) {
			end = to
		}
		out = append(out, dayInterval{Start: start, End: end})
		cur = next
		if !cur.Before(to) {
			break
		}
	}
	return out
}

func scanBrainDir(brainPath string, from, to time.Time, intervals []dayInterval, pt *projectTotals, seenConv map[string]bool) error {
	entries, err := os.ReadDir(brainPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}
		if seenConv != nil && seenConv[ent.Name()] {
			continue
		}
		convDir := filepath.Join(brainPath, ent.Name())
		logsDir := filepath.Join(convDir, ".system_generated", "logs")
		candidates := []string{
			filepath.Join(logsDir, "transcript_full.jsonl"),
			filepath.Join(logsDir, "transcript.jsonl"),
		}
		var foundAny bool
		for _, tf := range candidates {
			fi, err := os.Stat(tf)
			if err != nil {
				continue
			}
			foundAny = true
			// Fast skip: a transcript whose mtime precedes `from` cannot hold lines created >= `from`.
			if fi.ModTime().Before(from) {
				continue
			}
			metered, err := scanTranscriptFile(tf, from, to, intervals, pt)
			if err != nil {
				return err
			}
			if metered > 0 {
				break
			}
		}
		if foundAny && seenConv != nil {
			seenConv[ent.Name()] = true
		}
	}
	return nil
}

func scanTranscriptFile(path string, from, to time.Time, intervals []dayInterval, pt *projectTotals) (int, error) {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	defer f.Close()

	metered := 0
	reader := bufio.NewReaderSize(f, 64*1024)
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			if bytes.Contains(line, []byte("input_tokens")) || bytes.Contains(line, []byte("output_tokens")) || bytes.Contains(line, []byte("cache_read_tokens")) {
				var rec transcriptTokenLine
				if json.Unmarshal(line, &rec) == nil && rec.CreatedAt != "" {
					if ts, parseErr := time.Parse(time.RFC3339Nano, rec.CreatedAt); parseErr == nil {
						metered++
						if !ts.Before(from) && ts.Before(to) {
							if idx := findBucket(intervals, ts); idx >= 0 {
								pt.buckets[idx].input += rec.InputTokens
								pt.buckets[idx].cacheRead += rec.CacheReadTokens
								pt.buckets[idx].output += rec.OutputTokens
								pt.totalUncached += rec.InputTokens + rec.OutputTokens
							}
						}
					}
				}
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return metered, err
		}
	}
	return metered, nil
}

func findBucket(intervals []dayInterval, ts time.Time) int {
	for i, iv := range intervals {
		if !ts.Before(iv.Start) && ts.Before(iv.End) {
			return i
		}
	}
	return -1
}

// DiscoverBrainDirs finds all deduplicated Antigravity brain directories from
// the configured tokenbadger profile (or default home roots if unconfigured).
func DiscoverBrainDirs(profilePath string) ([]BrainDir, error) {
	return DiscoverBrainDirsWithConfig(profilePath, config.LoadCollectorConfig())
}

// DiscoverBrainDirsWithConfig finds deduplicated Antigravity brain directories
// using the supplied CollectorConfig for ExtraSubHomes and HomePathResolvers.
func DiscoverBrainDirsWithConfig(profilePath string, collectorCfg config.CollectorConfig) ([]BrainDir, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		home = ""
	}

	var prof config.Profile
	loaded := false
	if profilePath != "" {
		p, err := config.Load(profilePath)
		if err != nil {
			return nil, err
		}
		prof = p
		loaded = true
	} else {
		if p, err := config.Load(""); err == nil {
			prof = p
			loaded = true
		}
	}

	if !loaded {
		if home != "" {
			prof.CollectionPaths = []string{
				filepath.Join(home, "code"),
				filepath.Join(home, "projects"),
			}
			prof.Workspaces = []string{
				filepath.Join(home, ".dotfiles"),
			}
		}
	}

	ignoreNames := map[string]bool{}
	for _, n := range prof.IgnoreNames {
		if n != "" {
			ignoreNames[n] = true
		}
	}
	ignorePaths := map[string]bool{}
	for _, p := range prof.IgnorePaths {
		if p == "" {
			continue
		}
		ignorePaths[filepath.Clean(p)] = true
		if canon, err := filepath.EvalSymlinks(p); err == nil {
			ignorePaths[canon] = true
		}
	}

	workspaces := collectWorkspaces(prof.CollectionPaths, prof.Workspaces, ignoreNames, ignorePaths)

	seenBrain := map[string]bool{}
	var raw []rawBrain

	addBrain := func(wsKey, base, candidate string) {
		canon, err := filepath.EvalSymlinks(candidate)
		if err != nil {
			return
		}
		fi, err := os.Stat(canon)
		if err != nil || !fi.IsDir() {
			return
		}
		if seenBrain[canon] {
			return
		}
		seenBrain[canon] = true
		raw = append(raw, rawBrain{wsKey: wsKey, base: base, path: canon})
	}

	var validSubs []string
	for _, rawSub := range collectorCfg.ExtraSubHomes {
		s := strings.TrimSpace(rawSub)
		if s == "" {
			continue
		}
		clean := filepath.Clean(filepath.FromSlash(s))
		if filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
			continue
		}
		validSubs = append(validSubs, clean)
	}

	for _, ws := range workspaces {
		for _, rel := range []string{
			filepath.Join(".yolo", "unified-home", ".gemini", "antigravity-cli", "brain"),
			filepath.Join(".yolo", "unified-home", ".gemini", "antigravity", "brain"),
			filepath.Join(".yolo", "home", "gemini", "antigravity-cli", "brain"),
			filepath.Join(".yolo", "home", "gemini", "antigravity", "brain"),
		} {
			addBrain(ws, filepath.Base(ws), filepath.Join(ws, rel))
		}
		for _, tail := range []string{
			filepath.Join("home", "gemini", "antigravity-cli", "brain"),
			filepath.Join("home", "gemini", "antigravity", "brain"),
		} {
			pattern := filepath.Join(escapeGlob(ws), ".yolo", "setups", "*", tail)
			matches, _ := filepath.Glob(pattern)
			sort.Strings(matches)
			for _, m := range matches {
				addBrain(ws, filepath.Base(ws), m)
			}
		}
		for _, sub := range validSubs {
			for _, homeDir := range []string{
				filepath.Join(ws, ".yolo", "unified-home"),
				filepath.Join(ws, ".yolo", "home"),
			} {
				p := filepath.Join(homeDir, filepath.FromSlash(sub))
				for _, cand := range subHomeBrainCandidates(p, sub) {
					addBrain(ws, filepath.Base(ws), cand)
				}
			}
		}
	}

	if len(collectorCfg.HomePathResolvers) > 0 && len(workspaces) > 0 {
		homeRels := []string{
			".gemini/antigravity-cli/brain",
			".gemini/antigravity/brain",
		}
		homeRels = append(homeRels, validSubs...)
		for _, r := range config.ResolveHomePaths(context.Background(), collectorCfg.HomePathResolvers, workspaces, homeRels) {
			wsKey := r.Workspace
			baseLabel := filepath.Base(r.Workspace)
			if wsKey == "" {
				wsKey = "host"
				baseLabel = "host"
			}
			for _, cand := range subHomeBrainCandidates(r.HostPath, r.HomeRel) {
				addBrain(wsKey, baseLabel, cand)
			}
		}
	}

	if home != "" {
		for _, rel := range []string{
			filepath.Join(".gemini", "antigravity-cli", "brain"),
			filepath.Join(".gemini", "antigravity", "brain"),
		} {
			addBrain("host", "host", filepath.Join(home, rel))
		}
		for _, sub := range validSubs {
			p := filepath.Join(home, filepath.FromSlash(sub))
			for _, cand := range subHomeBrainCandidates(p, sub) {
				addBrain("host", "host", cand)
			}
		}
	}

	labels := disambiguateLabels(rawMapWorkspaces(raw))
	out := make([]BrainDir, len(raw))
	for i, r := range raw {
		out[i] = BrainDir{
			WorkspaceKey: r.wsKey,
			Label:        labels[r.wsKey],
			Path:         r.path,
		}
	}
	return out, nil
}

func subHomeBrainCandidates(basePath, subHome string) []string {
	norm := strings.TrimSuffix(filepath.ToSlash(filepath.Clean(subHome)), "/")
	switch {
	case strings.HasSuffix(norm, "/brain"), norm == "brain":
		return []string{basePath}
	case strings.HasSuffix(norm, "/antigravity-cli"), norm == "antigravity-cli",
		strings.HasSuffix(norm, "/antigravity"), norm == "antigravity":
		return []string{filepath.Join(basePath, "brain")}
	case strings.HasSuffix(norm, "/.gemini"), norm == ".gemini",
		strings.HasSuffix(norm, "/gemini"), norm == "gemini":
		return []string{
			filepath.Join(basePath, "antigravity-cli", "brain"),
			filepath.Join(basePath, "antigravity", "brain"),
		}
	default:
		return []string{
			filepath.Join(basePath, ".gemini", "antigravity-cli", "brain"),
			filepath.Join(basePath, ".gemini", "antigravity", "brain"),
		}
	}
}

type rawBrain struct {
	wsKey string
	base  string
	path  string
}

func rawMapWorkspaces(raw []rawBrain) map[string]string {
	m := map[string]string{}
	for _, r := range raw {
		m[r.wsKey] = r.base
	}
	return m
}

func collectWorkspaces(collectionPaths, explicit []string, ignoreNames, ignorePaths map[string]bool) []string {
	seen := map[string]bool{}
	var out []string
	add := func(p string) {
		if p == "" {
			return
		}
		clean := filepath.Clean(p)
		if ignorePaths[clean] || ignoreNames[filepath.Base(clean)] {
			return
		}
		canon, err := filepath.EvalSymlinks(clean)
		if err != nil {
			return
		}
		if ignorePaths[canon] || ignoreNames[filepath.Base(canon)] {
			return
		}
		fi, err := os.Stat(canon)
		if err != nil || !fi.IsDir() {
			return
		}
		if seen[canon] {
			return
		}
		seen[canon] = true
		out = append(out, canon)
	}

	for _, col := range collectionPaths {
		entries, err := os.ReadDir(col)
		if err != nil {
			continue
		}
		for _, ent := range entries {
			name := ent.Name()
			if ignoreNames[name] {
				continue
			}
			add(filepath.Join(col, name))
		}
	}
	for _, ws := range explicit {
		add(ws)
	}
	sort.Strings(out)
	return out
}

func disambiguateLabels(wsBase map[string]string) map[string]string {
	labels := make(map[string]string, len(wsBase))
	counts := map[string]int{}
	for k, base := range wsBase {
		labels[k] = base
		counts[base]++
	}
	// First collision pass: parent/base.
	for k := range wsBase {
		if counts[labels[k]] > 1 && k != "host" {
			parent := filepath.Base(filepath.Dir(k))
			if parent != "" && parent != "." && parent != string(filepath.Separator) {
				labels[k] = parent + "/" + filepath.Base(k)
			}
		}
	}
	counts2 := map[string]int{}
	for _, l := range labels {
		counts2[l]++
	}
	// Second collision pass: full canonical path.
	for k := range wsBase {
		if counts2[labels[k]] > 1 {
			labels[k] = k
		}
	}
	return labels
}

func escapeGlob(p string) string {
	r := strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`, `[`, `\[`)
	return r.Replace(p)
}
