package quota

import (
	"bufio"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// CachedTurn represents one parsed assistant message token record.
type CachedTurn struct {
	Timestamp time.Time `json:"ts"`
	Repo      string    `json:"repo"`
	Role      string    `json:"role"` // coordinator | worker
	Provider  string    `json:"provider"`
	Model     string    `json:"model"`
	Input     int64     `json:"input"`
	Output    int64     `json:"output"`
	CacheRead int64     `json:"cache_read"`
	Reasoning int64     `json:"reasoning"`
	Cost      float64   `json:"cost"`
	ID        string    `json:"id"`
}

// FileMetadata tracks modification state to skip unchanged files.
type FileMetadata struct {
	Path     string        `json:"path"`
	Mtime    int64         `json:"mtime"`
	Size     int64         `json:"size"`
	Turns    []*CachedTurn `json:"turns"`
	ParsedAt time.Time     `json:"parsed_at"`
}

// SessionCache manages multi-repo session traces with incremental disk caching.
type SessionCache struct {
	mu        sync.RWMutex
	cacheFile string
	files     map[string]*FileMetadata
}

// NewSessionCache constructs or loads a SessionCache at cacheFile.
func NewSessionCache(cacheFile string) (*SessionCache, error) {
	if cacheFile == "" {
		cacheFile = filepath.Join(resolveDurableDir(), "quota_session_cache.json")
	} else if fi, err := os.Stat(cacheFile); err == nil && fi.IsDir() {
		cacheFile = filepath.Join(cacheFile, "quota_session_cache.json")
	}

	sc := &SessionCache{
		cacheFile: cacheFile,
		files:     make(map[string]*FileMetadata),
	}

	_ = sc.load()
	return sc, nil
}

func (sc *SessionCache) load() error {
	sc.mu.Lock()
	defer sc.mu.Unlock()

	data, err := os.ReadFile(sc.cacheFile)
	if err != nil {
		return err
	}

	var disk struct {
		Files map[string]*FileMetadata `json:"files"`
	}
	if err := json.Unmarshal(data, &disk); err != nil {
		return err
	}
	sc.files = disk.Files
	return nil
}

// Reload re-reads the cache file from disk into memory.
func (sc *SessionCache) Reload() error {
	return sc.load()
}

// CacheFilePath returns the path to the disk cache file.
func (sc *SessionCache) CacheFilePath() string {
	sc.mu.RLock()
	defer sc.mu.RUnlock()
	return sc.cacheFile
}

// IndexedFilesCount returns the number of files currently indexed.
func (sc *SessionCache) IndexedFilesCount() int {
	sc.mu.RLock()
	defer sc.mu.RUnlock()
	return len(sc.files)
}

// Files returns a snapshot copy of the indexed files map.
func (sc *SessionCache) Files() map[string]*FileMetadata {
	sc.mu.RLock()
	defer sc.mu.RUnlock()
	res := make(map[string]*FileMetadata, len(sc.files))
	for k, v := range sc.files {
		res[k] = v
	}
	return res
}

// SessionTurn binds a turn to its enclosing file metadata.
type SessionTurn struct {
	File *FileMetadata
	Turn *CachedTurn
}

// AllTurns returns a slice of all cached turns with their corresponding file metadata.
func (sc *SessionCache) AllTurns() []SessionTurn {
	sc.mu.RLock()
	defer sc.mu.RUnlock()
	var res []SessionTurn
	for _, meta := range sc.files {
		if meta == nil {
			continue
		}
		for _, t := range meta.Turns {
			if t != nil {
				res = append(res, SessionTurn{File: meta, Turn: t})
			}
		}
	}
	return res
}

// BackfillTurn adds an upstream turn to a synthetic or session file in the cache.
// Returns true if added, false if already exists by ID.
func (sc *SessionCache) BackfillTurn(sessionID string, turn *CachedTurn) bool {
	sc.mu.Lock()
	defer sc.mu.Unlock()

	if turn == nil {
		return false
	}

	// Deduplication by turn.ID
	if turn.ID != "" {
		for _, meta := range sc.files {
			if meta == nil {
				continue
			}
			for _, t := range meta.Turns {
				if t != nil && t.ID == turn.ID {
					return false
				}
			}
		}
	}

	pathKey := fmt.Sprintf("openrouter://upstream/%s", sessionID)
	if sessionID == "" {
		pathKey = fmt.Sprintf("openrouter://upstream/%s", turn.ID)
	}

	meta, exists := sc.files[pathKey]
	if !exists || meta == nil {
		meta = &FileMetadata{
			Path:     pathKey,
			Mtime:    time.Now().UnixNano(),
			ParsedAt: time.Now().UTC(),
		}
		sc.files[pathKey] = meta
	}

	meta.Turns = append(meta.Turns, turn)
	return true
}

// Save persists the session cache index to disk.
func (sc *SessionCache) Save() error {
	sc.mu.RLock()
	defer sc.mu.RUnlock()

	if err := os.MkdirAll(filepath.Dir(sc.cacheFile), 0755); err != nil {
		return err
	}

	disk := struct {
		Files map[string]*FileMetadata `json:"files"`
	}{
		Files: sc.files,
	}

	data, err := json.Marshal(disk)
	if err != nil {
		return err
	}

	tmp := fmt.Sprintf("%s.tmp.%d", sc.cacheFile, os.Getpid())
	if err := os.WriteFile(tmp, data, 0644); err != nil {
		return err
	}
	return os.Rename(tmp, sc.cacheFile)
}

// ScanRoots crawls active workspace roots and incrementally indexes session files.
func (sc *SessionCache) ScanRoots(roots []string) (reused int, parsed int, err error) {
	candidateFiles := make(map[string]struct{})

	// Expand known session directories if general roots are passed
	var targetDirs []string
	for _, root := range roots {
		if strings.HasSuffix(root, "sessions") {
			targetDirs = append(targetDirs, root)
			continue
		}
		// Check for repo subdirectories
		subSessionGlobs := []string{
			filepath.Join(root, "*", ".yolo", "home", "pi", "agent", "sessions"),
			filepath.Join(root, "*", ".pi", "agent", "sessions"),
			filepath.Join(root, ".yolo", "home", "pi", "agent", "sessions"),
			filepath.Join(root, ".pi", "agent", "sessions"),
			filepath.Join(root, "agent", "sessions"),
		}
		matchedAny := false
		for _, g := range subSessionGlobs {
			if matches, _ := filepath.Glob(g); len(matches) > 0 {
				targetDirs = append(targetDirs, matches...)
				matchedAny = true
			}
		}
		if !matchedAny {
			// Fallback: walk root directly
			targetDirs = append(targetDirs, root)
		}
	}

	for _, sDir := range targetDirs {
		_ = filepath.Walk(sDir, func(path string, info os.FileInfo, walkErr error) error {
			if walkErr != nil || info == nil {
				return nil
			}
			name := info.Name()
			if info.IsDir() {
				if name == "node_modules" || name == ".git" || name == "target" || name == "dist" || name == ".venv" {
					return filepath.SkipDir
				}
				return nil
			}

			if strings.HasSuffix(name, ".jsonl") && !strings.HasSuffix(name, ".recap-usage.jsonl") {
				candidateFiles[path] = struct{}{}
			}
			return nil
		})
	}

	sc.mu.Lock()
	defer sc.mu.Unlock()

	for path := range candidateFiles {
		fi, err := os.Stat(path)
		if err != nil {
			continue
		}

		mtime := fi.ModTime().UnixNano()
		size := fi.Size()

		meta, exists := sc.files[path]
		if exists && meta.Mtime == mtime && meta.Size == size {
			reused++
			continue
		}

		// Parse file
		turns := parseSessionFile(path)
		sc.files[path] = &FileMetadata{
			Path:     path,
			Mtime:    mtime,
			Size:     size,
			Turns:    turns,
			ParsedAt: time.Now().UTC(),
		}
		parsed++
	}

	return reused, parsed, nil
}

func parseSessionFile(path string) []*CachedTurn {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()

	repo := inferRepo(path)
	role := "coordinator"
	if strings.Contains(path, "/run-") || filepath.Base(path) == "session.jsonl" {
		role = "worker"
	}

	var turns []*CachedTurn
	scanner := bufio.NewScanner(f)
	buf := make([]byte, 1024*1024)
	scanner.Buffer(buf, 10*1024*1024)

	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 || !strings.Contains(string(line), `"assistant"`) {
			continue
		}

		var obj struct {
			Type      string `json:"type"`
			Timestamp any    `json:"timestamp"`
			Message   struct {
				Role       string `json:"role"`
				Model      string `json:"model"`
				Provider   string `json:"provider"`
				ResponseID string `json:"responseId"`
				Timestamp  any    `json:"timestamp"`
				Usage      struct {
					Input     int64 `json:"input"`
					Output    int64 `json:"output"`
					CacheRead int64 `json:"cacheRead"`
					Reasoning int64 `json:"reasoning"`
					Cost      any   `json:"cost"`
					Provider  struct {
						Raw struct {
							Cost any `json:"cost"`
						} `json:"raw"`
					} `json:"provider"`
				} `json:"usage"`
			} `json:"message"`
		}

		if err := json.Unmarshal(line, &obj); err != nil {
			continue
		}

		if obj.Message.Role != "assistant" {
			continue
		}

		ts, ok := parseAnyTimestamp(obj.Timestamp)
		if !ok {
			ts, ok = parseAnyTimestamp(obj.Message.Timestamp)
			if !ok {
				continue
			}
		}

		u := obj.Message.Usage
		cost := extractCost(u.Cost)
		if cost == 0 {
			cost = extractCost(u.Provider.Raw.Cost)
		}

		provider := obj.Message.Provider
		if provider == "" {
			provider = "unknown"
		}
		model := obj.Message.Model
		if model == "" {
			model = "unknown"
		}

		turns = append(turns, &CachedTurn{
			Timestamp: ts.UTC(),
			Repo:      repo,
			Role:      role,
			Provider:  provider,
			Model:     model,
			Input:     u.Input,
			Output:    u.Output,
			CacheRead: u.CacheRead,
			Reasoning: u.Reasoning,
			Cost:      cost,
			ID:        obj.Message.ResponseID,
		})
	}

	return turns
}

func inferRepo(path string) string {
	if repo := inferRepoUnder(path, "/ctx"); repo != "" {
		return repo
	}
	if home, err := os.UserHomeDir(); err == nil {
		if repo := inferRepoUnder(path, home); repo != "" {
			return repo
		}
	}
	if strings.Contains(path, "/workspace") {
		return "workspace"
	}
	return "other"
}

// inferRepoUnder returns "code/<repo>", "projects/<repo>", or "dotfiles" for a
// session path inside base's code/projects/dotfiles trees; "" when the path
// lies outside base. base is a jail mount (/ctx) or a host home directory.
func inferRepoUnder(path, base string) string {
	if base == "" {
		return ""
	}
	base = strings.TrimSuffix(base, "/")
	if rel, ok := strings.CutPrefix(path, base+"/code/"); ok {
		if repo := strings.SplitN(rel, "/", 2)[0]; repo != "" {
			return "code/" + repo
		}
	}
	if rel, ok := strings.CutPrefix(path, base+"/projects/"); ok {
		if repo := strings.SplitN(rel, "/", 2)[0]; repo != "" {
			return "projects/" + repo
		}
	}
	if strings.HasPrefix(path, base+"/.dotfiles") {
		return "dotfiles"
	}
	return ""
}

func extractCost(v any) float64 {
	switch c := v.(type) {
	case float64:
		return c
	case map[string]any:
		if tot, ok := c["total"].(float64); ok {
			return tot
		}
	}
	return 0
}

// matchMuseTurn reports whether a cached turn belongs to Meta Muse quota.
// Live Pi sessions record provider "meta" (not "metamuse") with models like
// "muse-spark-1.3-contributor" or "meta/muse-spark-1.3-contributor", so the
// provider check must accept the observed aliases and both checks must be
// case-insensitive; otherwise turns with an unrecognized model string
// (e.g. the "unknown" parse fallback) are silently dropped from edges.
func matchMuseTurn(provider, model string) bool {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "metamuse", "meta", "meta-muse", "mimo", "muse":
		return true
	}
	if lp := strings.ToLower(provider); strings.Contains(lp, "metamuse") || strings.Contains(lp, "mimo") {
		return true
	}
	lm := strings.ToLower(model)
	return strings.Contains(lm, "mimo") || strings.Contains(lm, "muse")
}

// matchPlanTurn reports whether a cached turn belongs to planID's quota.
// Shared by AggregateInterval and aggregateModelsByInterval so edge-level
// totals and per-model splits always agree on membership.
func matchPlanTurn(planID, provider, model string) bool {
	switch planID {
	case "openai-codex":
		return provider == "openai-codex" || strings.Contains(model, "gpt-6")
	case "metamuse-coder", "metamuse", "muse":
		return matchMuseTurn(provider, model)
	case "openrouter":
		return provider == "openrouter" || strings.Contains(model, "floor")
	default:
		return strings.Contains(provider, planID) || strings.Contains(model, planID)
	}
}

// AggregateInterval calculates token usage matching plan within [start, end].
// It returns nil when no cached turn matches, so callers can distinguish
// "no token evidence" (nil, edge omits Tokens) from a measured window.
func (sc *SessionCache) AggregateInterval(planID string, start, end time.Time, plan *Plan) *TokenBreakdown {
	sc.mu.RLock()
	defer sc.mu.RUnlock()

	tb := &TokenBreakdown{}

	for _, meta := range sc.files {
		if meta == nil {
			continue
		}
		for _, turn := range meta.Turns {
			if turn == nil {
				continue
			}
			if turn.Timestamp.Before(start) || turn.Timestamp.After(end) {
				continue
			}

			// Plan matching check (shared with per-model splits).
			if !matchPlanTurn(planID, turn.Provider, turn.Model) {
				continue
			}

			tb.Calls++
			tb.UncachedInput += turn.Input
			tb.CachedInput += turn.CacheRead
			tb.Output += turn.Output
			tb.Reasoning += turn.Reasoning
			tb.Total += (turn.Input + turn.CacheRead + turn.Output)

			// Compute list cost
			rate := RateCard{}
			if plan != nil {
				rate = plan.DefaultRates
				if custom, ok := plan.ModelRates[turn.Model]; ok {
					rate = custom
				}
			}
			turnCost := (float64(turn.Input) * rate.InputPerMillion / 1e6) +
				(float64(turn.CacheRead) * rate.CachedPerMillion / 1e6) +
				(float64(turn.Output) * rate.OutputPerMillion / 1e6)

			tb.ListCost += turnCost
		}
	}

	if tb.Calls == 0 {
		return nil
	}

	return tb
}

// QueryFilter parameters for multi-session ad hoc analysis.
type QueryFilter struct {
	Since    time.Time
	Until    time.Time
	Repo     string
	Provider string
	Model    string
	Role     string
}

// QueryRow summarizes usage for one aggregation key.
type QueryRow struct {
	Repo      string  `json:"repo"`
	Role      string  `json:"role"`
	Provider  string  `json:"provider"`
	Model     string  `json:"model"`
	Turns     int     `json:"turns"`
	Cost      float64 `json:"cost"`
	InputTok  int64   `json:"input_tok"`
	OutputTok int64   `json:"output_tok"`
	CacheTok  int64   `json:"cache_tok"`
}

// QueryResult returns aggregated query rows and totals.
type QueryResult struct {
	Rows       []*QueryRow `json:"rows"`
	TotalCost  float64     `json:"total_cost"`
	TotalTurns int         `json:"total_turns"`
	TotalInp   int64       `json:"total_input"`
	TotalOut   int64       `json:"total_output"`
	TotalCache int64       `json:"total_cache"`
}

// Query performs instant in-memory aggregation across cached session turns.
func (sc *SessionCache) Query(q QueryFilter) *QueryResult {
	sc.mu.RLock()
	defer sc.mu.RUnlock()

	grouped := make(map[string]*QueryRow)
	res := &QueryResult{}

	for _, meta := range sc.files {
		for _, t := range meta.Turns {
			if !q.Since.IsZero() && t.Timestamp.Before(q.Since) {
				continue
			}
			if !q.Until.IsZero() && t.Timestamp.After(q.Until) {
				continue
			}
			if q.Repo != "" && !strings.Contains(t.Repo, q.Repo) {
				continue
			}
			if q.Provider != "" && !strings.Contains(t.Provider, q.Provider) {
				continue
			}
			if q.Model != "" && !strings.Contains(t.Model, q.Model) {
				continue
			}
			if q.Role != "" && t.Role != q.Role {
				continue
			}

			key := fmt.Sprintf("%s|%s|%s|%s", t.Repo, t.Role, t.Provider, t.Model)
			row, exists := grouped[key]
			if !exists {
				row = &QueryRow{
					Repo:     t.Repo,
					Role:     t.Role,
					Provider: t.Provider,
					Model:    t.Model,
				}
				grouped[key] = row
			}

			row.Turns++
			row.Cost += t.Cost
			row.InputTok += t.Input
			row.OutputTok += t.Output
			row.CacheTok += t.CacheRead

			res.TotalTurns++
			res.TotalCost += t.Cost
			res.TotalInp += t.Input
			res.TotalOut += t.Output
			res.TotalCache += t.CacheRead
		}
	}

	for _, r := range grouped {
		res.Rows = append(res.Rows, r)
	}

	sort.Slice(res.Rows, func(i, j int) bool {
		return res.Rows[i].Cost > res.Rows[j].Cost
	})

	return res
}

// SessionsSummary reports aggregated session economics and role attribution.
type SessionsSummary struct {
	SummaryWindow WindowSummary          `json:"summary_window"`
	ByRole        map[string]RoleSummary `json:"by_role"`
	ByRepository  []RepoSummary          `json:"by_repository"`
}

type WindowSummary struct {
	Since             string  `json:"since,omitempty"`
	TotalSessions     int     `json:"total_sessions"`
	TotalTurns        int     `json:"total_turns"`
	TotalTokens       int64   `json:"total_tokens"`
	ActualCostUSD     float64 `json:"actual_cost_usd"`
	ShadowListCostUSD float64 `json:"shadow_list_cost_usd"`
}

type RoleSummary struct {
	Turns                    int      `json:"turns"`
	TotalTokens              int64    `json:"total_tokens"`
	OutputTokens             int64    `json:"output_tokens"`
	ReasoningTokens          int64    `json:"reasoning_tokens"`
	ReasoningRatioPct        float64  `json:"reasoning_ratio_pct"`
	ShadowCostUSD            float64  `json:"shadow_cost_usd"`
	ActualCostUSD            float64  `json:"actual_cost_usd"`
	PrimaryModels            []string `json:"primary_models"`
	AverageTurnContextTokens int64    `json:"average_turn_context_tokens"`
}

type RepoSummary struct {
	Repo            string  `json:"repo"`
	Sessions        int     `json:"sessions"`
	TotalTokens     int64   `json:"total_tokens"`
	CacheReadTokens int64   `json:"cache_read_tokens"`
	CacheHitRatePct float64 `json:"cache_hit_rate_pct"`
}

// Summarize aggregates session metrics across roles and repositories.
func (sc *SessionCache) Summarize(q QueryFilter) *SessionsSummary {
	sc.mu.RLock()
	defer sc.mu.RUnlock()

	summary := &SessionsSummary{
		ByRole: map[string]RoleSummary{
			"coordinator": {},
			"worker":      {},
		},
		ByRepository: []RepoSummary{},
	}

	if !q.Since.IsZero() {
		summary.SummaryWindow.Since = q.Since.Format(time.RFC3339)
	}

	type roleAccum struct {
		turns        int
		inputTokens  int64
		outputTokens int64
		cacheTokens  int64
		reasonTokens int64
		shadowCost   float64
		actualCost   float64
		modelCounts  map[string]int
	}

	roleAcc := map[string]*roleAccum{
		"coordinator": {modelCounts: make(map[string]int)},
		"worker":      {modelCounts: make(map[string]int)},
	}

	type repoAccum struct {
		sessions  map[string]struct{}
		inputTok  int64
		outputTok int64
		cacheTok  int64
	}
	repoAcc := make(map[string]*repoAccum)

	matchingSessions := make(map[string]struct{})

	for path, meta := range sc.files {
		sessionMatched := false
		for _, t := range meta.Turns {
			if !q.Since.IsZero() && t.Timestamp.Before(q.Since) {
				continue
			}
			if !q.Until.IsZero() && t.Timestamp.After(q.Until) {
				continue
			}
			if q.Repo != "" && !strings.Contains(t.Repo, q.Repo) {
				continue
			}
			if q.Provider != "" && !strings.Contains(t.Provider, q.Provider) {
				continue
			}
			if q.Model != "" && !strings.Contains(t.Model, q.Model) {
				continue
			}
			if q.Role != "" && t.Role != q.Role {
				continue
			}

			sessionMatched = true
			matchingSessions[path] = struct{}{}

			summary.SummaryWindow.TotalTurns++
			turnTotalTokens := t.Input + t.Output + t.CacheRead
			summary.SummaryWindow.TotalTokens += turnTotalTokens

			isPayAsYouGo := strings.Contains(t.Provider, "openrouter") || strings.Contains(t.Model, "floor")
			cost := t.Cost
			if cost == 0 {
				if strings.Contains(t.Model, "astra") {
					cost = (float64(t.Input)*10.0 + float64(t.CacheRead)*1.0 + float64(t.Output)*50.0) / 1e6
				} else if strings.Contains(t.Model, "sol") {
					cost = (float64(t.Input)*2.0 + float64(t.CacheRead)*0.10 + float64(t.Output)*10.0) / 1e6
				} else if strings.Contains(t.Model, "luna") {
					cost = (float64(t.Input)*0.10 + float64(t.CacheRead)*0.01 + float64(t.Output)*0.50) / 1e6
				}
			}

			if isPayAsYouGo {
				summary.SummaryWindow.ActualCostUSD += cost
			}
			summary.SummaryWindow.ShadowListCostUSD += cost

			rRole := t.Role
			if rRole != "worker" {
				rRole = "coordinator"
			}
			ra := roleAcc[rRole]
			ra.turns++
			ra.inputTokens += t.Input
			ra.outputTokens += t.Output
			ra.cacheTokens += t.CacheRead
			ra.reasonTokens += t.Reasoning
			ra.shadowCost += cost
			if isPayAsYouGo {
				ra.actualCost += cost
			}
			if t.Model != "" {
				ra.modelCounts[t.Model]++
			}

			rp := t.Repo
			if rp == "" {
				rp = "other"
			}
			re, ok := repoAcc[rp]
			if !ok {
				re = &repoAccum{sessions: make(map[string]struct{})}
				repoAcc[rp] = re
			}
			re.sessions[path] = struct{}{}
			re.inputTok += t.Input
			re.outputTok += t.Output
			re.cacheTok += t.CacheRead
		}
		if sessionMatched {
			matchingSessions[path] = struct{}{}
		}
	}

	summary.SummaryWindow.TotalSessions = len(matchingSessions)

	for roleKey, ra := range roleAcc {
		rs := RoleSummary{
			Turns:           ra.turns,
			TotalTokens:     ra.inputTokens + ra.outputTokens + ra.cacheTokens,
			OutputTokens:    ra.outputTokens,
			ReasoningTokens: ra.reasonTokens,
			ShadowCostUSD:   ra.shadowCost,
			ActualCostUSD:   ra.actualCost,
		}
		if ra.outputTokens > 0 {
			rs.ReasoningRatioPct = (float64(ra.reasonTokens) / float64(ra.outputTokens)) * 100.0
		}
		if ra.turns > 0 {
			rs.AverageTurnContextTokens = (ra.inputTokens + ra.cacheTokens) / int64(ra.turns)
		}

		type mPair struct {
			model string
			count int
		}
		var pairs []mPair
		for m, c := range ra.modelCounts {
			pairs = append(pairs, mPair{model: m, count: c})
		}
		sort.Slice(pairs, func(i, j int) bool {
			return pairs[i].count > pairs[j].count
		})
		for i := 0; i < len(pairs) && i < 3; i++ {
			rs.PrimaryModels = append(rs.PrimaryModels, pairs[i].model)
		}
		summary.ByRole[roleKey] = rs
	}

	for repoName, ra := range repoAcc {
		tot := ra.inputTok + ra.outputTok + ra.cacheTok
		hitRate := 0.0
		contextInp := ra.inputTok + ra.cacheTok
		if contextInp > 0 {
			hitRate = (float64(ra.cacheTok) / float64(contextInp)) * 100.0
		}
		summary.ByRepository = append(summary.ByRepository, RepoSummary{
			Repo:            repoName,
			Sessions:        len(ra.sessions),
			TotalTokens:     tot,
			CacheReadTokens: ra.cacheTok,
			CacheHitRatePct: hitRate,
		})
	}

	sort.Slice(summary.ByRepository, func(i, j int) bool {
		return summary.ByRepository[i].TotalTokens > summary.ByRepository[j].TotalTokens
	})

	return summary
}

func parseAnyTimestamp(v any) (time.Time, bool) {
	if v == nil {
		return time.Time{}, false
	}
	switch val := v.(type) {
	case string:
		if val == "" {
			return time.Time{}, false
		}
		if t, err := time.Parse(time.RFC3339Nano, val); err == nil {
			return t.UTC(), true
		}
		if t, err := time.Parse(time.RFC3339, val); err == nil {
			return t.UTC(), true
		}
	case float64:
		if val > 1e11 { // ms
			return time.UnixMilli(int64(val)).UTC(), true
		}
		return time.Unix(int64(val), 0).UTC(), true
	case int64:
		if val > 1e11 {
			return time.UnixMilli(val).UTC(), true
		}
		return time.Unix(val, 0).UTC(), true
	}
	return time.Time{}, false
}

// ClassifyModelType classifies a model identifier into a canonical model family.
func ClassifyModelType(model string) string {
	m := strings.ToLower(model)
	switch {
	case strings.Contains(m, "gpt-6") || strings.Contains(m, "astra") || strings.Contains(m, "sol") || strings.Contains(m, "luna") || strings.Contains(m, "codex"):
		return "gpt-6"
	case strings.Contains(m, "deepseek"):
		return "deepseek"
	case strings.Contains(m, "mimo") || strings.Contains(m, "muse") || strings.Contains(m, "meta"):
		return "muse"
	case strings.Contains(m, "claude") || strings.Contains(m, "sonnet") || strings.Contains(m, "haiku") || strings.Contains(m, "opus"):
		return "claude"
	case strings.Contains(m, "gemini"):
		return "gemini"
	case strings.Contains(m, "qwen"):
		return "qwen"
	default:
		return "other"
	}
}

// TimeIncrementModelStats holds model token and cost details within a time increment.
type TimeIncrementModelStats struct {
	Model    string  `json:"model"`
	Provider string  `json:"provider"`
	Turns    int     `json:"turns"`
	Tokens   int64   `json:"tokens"`
	CostUSD  float64 `json:"cost_usd"`
}

// TimeIncrementRepoStats holds repository token and cost details within a time increment.
type TimeIncrementRepoStats struct {
	Repo    string  `json:"repo"`
	Turns   int     `json:"turns"`
	Tokens  int64   `json:"tokens"`
	CostUSD float64 `json:"cost_usd"`
}

// TimeIncrementSummary holds aggregated metrics for one hour or day bucket.
type TimeIncrementSummary struct {
	Period          string                             `json:"period"` // e.g. "2026-10-13 17:00" or "2026-10-13"
	StartTime       string                             `json:"start_time"`
	EndTime         string                             `json:"end_time"`
	Turns           int                                `json:"turns"`
	SessionsCount   int                                `json:"sessions_count"`
	TotalTokens     int64                              `json:"total_tokens"`
	InputTokens     int64                              `json:"input_tokens"`
	OutputTokens    int64                              `json:"output_tokens"`
	CacheReadTokens int64                              `json:"cache_read_tokens"`
	ReasoningTokens int64                              `json:"reasoning_tokens"`
	CacheHitRatePct float64                            `json:"cache_hit_rate_pct"`
	TotalCostUSD    float64                            `json:"total_cost_usd"`
	ByModel         map[string]TimeIncrementModelStats `json:"by_model"`
	ByRepo          map[string]TimeIncrementRepoStats  `json:"by_repo"`
	ByRole          map[string]int                     `json:"by_role"`
	TopModels       []string                           `json:"top_models"`
	TopRepos        []string                           `json:"top_repos"`
}

// TimeBreakdownFilter provides query parameters for temporal aggregation.
type TimeBreakdownFilter struct {
	Granularity string    // "hour" or "day" (default "hour")
	Repo        string    // project filter (empty = all)
	Model       string    // exact or partial model filter
	ModelType   string    // model family filter (e.g. "gpt-6", "deepseek", "muse", "claude", "gemini", "qwen")
	Provider    string    // provider filter
	Since       time.Time // start time
	Until       time.Time // end time
	Limit       int       // max increments to return
}

// TimeBreakdownResponse holds the temporal breakdown response.
type TimeBreakdownResponse struct {
	Granularity         string                 `json:"granularity"`
	FiltersApplied      map[string]string      `json:"filters_applied"`
	TotalPeriods        int                    `json:"total_periods"`
	TotalTurns          int                    `json:"total_turns"`
	TotalTokens         int64                  `json:"total_tokens"`
	TotalCostUSD        float64                `json:"total_cost_usd"`
	AvailableRepos      []string               `json:"available_repos"`
	AvailableModels     []string               `json:"available_models"`
	AvailableModelTypes []string               `json:"available_model_types"`
	AvailableProviders  []string               `json:"available_providers"`
	Increments          []TimeIncrementSummary `json:"increments"`
}

// IncrementSessionDetail represents a session record active within a specific time increment.
type IncrementSessionDetail struct {
	ID              string   `json:"id"`
	Path            string   `json:"path"`
	Repo            string   `json:"repo"`
	Turns           int      `json:"turns"`
	TotalTokens     int64    `json:"total_tokens"`
	CostUSD         float64  `json:"cost_usd"`
	CacheHitRatePct float64  `json:"cache_hit_rate_pct"`
	Models          []string `json:"models"`
	Roles           []string `json:"roles"`
	FirstTurn       string   `json:"first_turn"`
	LastTurn        string   `json:"last_turn"`
}

// IncrementDetailResponse holds full drilldown details for a single time period.
type IncrementDetailResponse struct {
	Period          string                    `json:"period"`
	Granularity     string                    `json:"granularity"`
	StartTime       string                    `json:"start_time"`
	EndTime         string                    `json:"end_time"`
	TotalTurns      int                       `json:"total_turns"`
	TotalTokens     int64                     `json:"total_tokens"`
	TotalCostUSD    float64                   `json:"total_cost_usd"`
	CacheHitRatePct float64                   `json:"cache_hit_rate_pct"`
	Sessions        []IncrementSessionDetail  `json:"sessions"`
	Models          []TimeIncrementModelStats `json:"models"`
	Repos           []TimeIncrementRepoStats  `json:"repos"`
	RecentTurns     []*CachedTurn             `json:"recent_turns,omitempty"`
}

// TimeBreakdown aggregates turns into hourly or daily time increments.
func (sc *SessionCache) TimeBreakdown(q TimeBreakdownFilter) *TimeBreakdownResponse {
	sc.mu.RLock()
	defer sc.mu.RUnlock()

	granularity := strings.ToLower(q.Granularity)
	if granularity != "day" {
		granularity = "hour"
	}

	reposSet := make(map[string]struct{})
	modelsSet := make(map[string]struct{})
	modelTypesSet := make(map[string]struct{})
	providersSet := make(map[string]struct{})

	type bucketAccum struct {
		period       string
		startTime    time.Time
		endTime      time.Time
		turns        int
		sessionPaths map[string]struct{}
		inputTok     int64
		outputTok    int64
		cacheTok     int64
		reasonTok    int64
		costUSD      float64
		byModel      map[string]*TimeIncrementModelStats
		byRepo       map[string]*TimeIncrementRepoStats
		byRole       map[string]int
	}

	buckets := make(map[string]*bucketAccum)
	var grandTurns int
	var grandTokens int64
	var grandCost float64

	for path, meta := range sc.files {
		if meta == nil {
			continue
		}
		for _, turn := range meta.Turns {
			if turn == nil {
				continue
			}

			if turn.Repo != "" {
				reposSet[turn.Repo] = struct{}{}
			}
			if turn.Model != "" {
				modelsSet[turn.Model] = struct{}{}
				mType := ClassifyModelType(turn.Model)
				modelTypesSet[mType] = struct{}{}
			}
			if turn.Provider != "" {
				providersSet[turn.Provider] = struct{}{}
			}

			// Filtering
			if !q.Since.IsZero() && turn.Timestamp.Before(q.Since) {
				continue
			}
			if !q.Until.IsZero() && turn.Timestamp.After(q.Until) {
				continue
			}
			if q.Repo != "" && !strings.Contains(turn.Repo, q.Repo) {
				continue
			}
			if q.Model != "" && !strings.Contains(turn.Model, q.Model) {
				continue
			}
			if q.ModelType != "" && ClassifyModelType(turn.Model) != q.ModelType {
				continue
			}
			if q.Provider != "" && !strings.Contains(turn.Provider, q.Provider) {
				continue
			}

			// Time bucket determination
			var periodStr string
			var bucketStart, bucketEnd time.Time
			ts := turn.Timestamp.UTC()

			if granularity == "day" {
				bucketStart = time.Date(ts.Year(), ts.Month(), ts.Day(), 0, 0, 0, 0, time.UTC)
				bucketEnd = bucketStart.Add(24 * time.Hour)
				periodStr = bucketStart.Format("2006-01-02")
			} else {
				bucketStart = ts.Truncate(time.Hour)
				bucketEnd = bucketStart.Add(time.Hour)
				periodStr = bucketStart.Format("2006-01-02 15:00")
			}

			b, exists := buckets[periodStr]
			if !exists {
				b = &bucketAccum{
					period:       periodStr,
					startTime:    bucketStart,
					endTime:      bucketEnd,
					sessionPaths: make(map[string]struct{}),
					byModel:      make(map[string]*TimeIncrementModelStats),
					byRepo:       make(map[string]*TimeIncrementRepoStats),
					byRole:       make(map[string]int),
				}
				buckets[periodStr] = b
			}

			b.turns++
			b.sessionPaths[path] = struct{}{}
			toks := turn.Input + turn.Output + turn.CacheRead
			b.inputTok += turn.Input
			b.outputTok += turn.Output
			b.cacheTok += turn.CacheRead
			b.reasonTok += turn.Reasoning
			b.costUSD += turn.Cost

			grandTurns++
			grandTokens += toks
			grandCost += turn.Cost

			if turn.Role != "" {
				b.byRole[turn.Role]++
			}

			if turn.Model != "" {
				ms, ok := b.byModel[turn.Model]
				if !ok {
					ms = &TimeIncrementModelStats{
						Model:    turn.Model,
						Provider: turn.Provider,
					}
					b.byModel[turn.Model] = ms
				}
				ms.Turns++
				ms.Tokens += toks
				ms.CostUSD += turn.Cost
			}

			if turn.Repo != "" {
				rs, ok := b.byRepo[turn.Repo]
				if !ok {
					rs = &TimeIncrementRepoStats{
						Repo: turn.Repo,
					}
					b.byRepo[turn.Repo] = rs
				}
				rs.Turns++
				rs.Tokens += toks
				rs.CostUSD += turn.Cost
			}
		}
	}

	// Sort periods newest first
	var periods []string
	for p := range buckets {
		periods = append(periods, p)
	}
	sort.Slice(periods, func(i, j int) bool {
		return periods[i] > periods[j]
	})

	limit := q.Limit
	if limit <= 0 {
		limit = 100
	}
	if len(periods) > limit {
		periods = periods[:limit]
	}

	var increments []TimeIncrementSummary
	for _, pStr := range periods {
		b := buckets[pStr]
		totTok := b.inputTok + b.outputTok + b.cacheTok
		hitRate := 0.0
		if totTok > 0 {
			hitRate = math.Round((float64(b.cacheTok)/float64(totTok))*1000) / 10
		}

		// Sort top models
		var modelList []*TimeIncrementModelStats
		for _, m := range b.byModel {
			modelList = append(modelList, m)
		}
		sort.Slice(modelList, func(i, j int) bool {
			return modelList[i].Tokens > modelList[j].Tokens
		})
		var topModels []string
		byModelMap := make(map[string]TimeIncrementModelStats)
		for idx, m := range modelList {
			byModelMap[m.Model] = *m
			if idx < 3 {
				topModels = append(topModels, m.Model)
			}
		}

		// Sort top repos
		var repoList []*TimeIncrementRepoStats
		for _, r := range b.byRepo {
			repoList = append(repoList, r)
		}
		sort.Slice(repoList, func(i, j int) bool {
			return repoList[i].Tokens > repoList[j].Tokens
		})
		var topRepos []string
		byRepoMap := make(map[string]TimeIncrementRepoStats)
		for idx, r := range repoList {
			byRepoMap[r.Repo] = *r
			if idx < 3 {
				topRepos = append(topRepos, r.Repo)
			}
		}

		increments = append(increments, TimeIncrementSummary{
			Period:          b.period,
			StartTime:       b.startTime.Format(time.RFC3339),
			EndTime:         b.endTime.Format(time.RFC3339),
			Turns:           b.turns,
			SessionsCount:   len(b.sessionPaths),
			TotalTokens:     totTok,
			InputTokens:     b.inputTok,
			OutputTokens:    b.outputTok,
			CacheReadTokens: b.cacheTok,
			ReasoningTokens: b.reasonTok,
			CacheHitRatePct: hitRate,
			TotalCostUSD:    math.Round(b.costUSD*10000) / 10000,
			ByModel:         byModelMap,
			ByRepo:          byRepoMap,
			ByRole:          b.byRole,
			TopModels:       topModels,
			TopRepos:        topRepos,
		})
	}

	var reposSlice []string
	for r := range reposSet {
		reposSlice = append(reposSlice, r)
	}
	sort.Strings(reposSlice)

	var modelsSlice []string
	for m := range modelsSet {
		modelsSlice = append(modelsSlice, m)
	}
	sort.Strings(modelsSlice)

	var modelTypesSlice []string
	for mt := range modelTypesSet {
		modelTypesSlice = append(modelTypesSlice, mt)
	}
	sort.Strings(modelTypesSlice)

	var providersSlice []string
	for pr := range providersSet {
		providersSlice = append(providersSlice, pr)
	}
	sort.Strings(providersSlice)

	filtersApplied := make(map[string]string)
	if q.Repo != "" {
		filtersApplied["repo"] = q.Repo
	}
	if q.Model != "" {
		filtersApplied["model"] = q.Model
	}
	if q.ModelType != "" {
		filtersApplied["model_type"] = q.ModelType
	}
	if q.Provider != "" {
		filtersApplied["provider"] = q.Provider
	}
	if !q.Since.IsZero() {
		filtersApplied["since"] = q.Since.Format(time.RFC3339)
	}
	if !q.Until.IsZero() {
		filtersApplied["until"] = q.Until.Format(time.RFC3339)
	}

	return &TimeBreakdownResponse{
		Granularity:         granularity,
		FiltersApplied:      filtersApplied,
		TotalPeriods:        len(increments),
		TotalTurns:          grandTurns,
		TotalTokens:         grandTokens,
		TotalCostUSD:        math.Round(grandCost*10000) / 10000,
		AvailableRepos:      reposSlice,
		AvailableModels:     modelsSlice,
		AvailableModelTypes: modelTypesSlice,
		AvailableProviders:  providersSlice,
		Increments:          increments,
	}
}

// TimeIncrementDetail provides deep drilldown details for a specific hour or day increment.
func (sc *SessionCache) TimeIncrementDetail(period string, q TimeBreakdownFilter) *IncrementDetailResponse {
	sc.mu.RLock()
	defer sc.mu.RUnlock()

	granularity := strings.ToLower(q.Granularity)
	if granularity != "day" {
		granularity = "hour"
	}

	res := &IncrementDetailResponse{
		Period:      period,
		Granularity: granularity,
		Sessions:    []IncrementSessionDetail{},
		Models:      []TimeIncrementModelStats{},
		Repos:       []TimeIncrementRepoStats{},
	}

	type sessAccum struct {
		path      string
		repo      string
		turns     int
		inputTok  int64
		outputTok int64
		cacheTok  int64
		costUSD   float64
		models    map[string]struct{}
		roles     map[string]struct{}
		firstTurn time.Time
		lastTurn  time.Time
	}

	sessionsMap := make(map[string]*sessAccum)
	modelsMap := make(map[string]*TimeIncrementModelStats)
	reposMap := make(map[string]*TimeIncrementRepoStats)
	var matchingTurns []*CachedTurn

	var bucketStart, bucketEnd time.Time
	if granularity == "day" {
		if t, err := time.Parse("2006-01-02", period); err == nil {
			bucketStart = t.UTC()
			bucketEnd = bucketStart.Add(24 * time.Hour)
		}
	} else {
		if t, err := time.Parse("2006-01-02 15:00", period); err == nil {
			bucketStart = t.UTC()
			bucketEnd = bucketStart.Add(time.Hour)
		}
	}

	res.StartTime = bucketStart.Format(time.RFC3339)
	res.EndTime = bucketEnd.Format(time.RFC3339)

	for path, meta := range sc.files {
		if meta == nil {
			continue
		}
		for _, turn := range meta.Turns {
			if turn == nil {
				continue
			}

			// Period match
			ts := turn.Timestamp.UTC()
			if !bucketStart.IsZero() && (ts.Before(bucketStart) || ts.After(bucketEnd) || ts.Equal(bucketEnd)) {
				continue
			}

			// Apply additional filters
			if q.Repo != "" && !strings.Contains(turn.Repo, q.Repo) {
				continue
			}
			if q.Model != "" && !strings.Contains(turn.Model, q.Model) {
				continue
			}
			if q.ModelType != "" && ClassifyModelType(turn.Model) != q.ModelType {
				continue
			}
			if q.Provider != "" && !strings.Contains(turn.Provider, q.Provider) {
				continue
			}

			toks := turn.Input + turn.Output + turn.CacheRead
			res.TotalTurns++
			res.TotalTokens += toks
			res.TotalCostUSD += turn.Cost
			matchingTurns = append(matchingTurns, turn)

			// Session grouping
			sa, ok := sessionsMap[path]
			if !ok {
				sa = &sessAccum{
					path:      path,
					repo:      turn.Repo,
					models:    make(map[string]struct{}),
					roles:     make(map[string]struct{}),
					firstTurn: ts,
					lastTurn:  ts,
				}
				sessionsMap[path] = sa
			}
			sa.turns++
			sa.inputTok += turn.Input
			sa.outputTok += turn.Output
			sa.cacheTok += turn.CacheRead
			sa.costUSD += turn.Cost
			if turn.Model != "" {
				sa.models[turn.Model] = struct{}{}
			}
			if turn.Role != "" {
				sa.roles[turn.Role] = struct{}{}
			}
			if ts.Before(sa.firstTurn) {
				sa.firstTurn = ts
			}
			if ts.After(sa.lastTurn) {
				sa.lastTurn = ts
			}

			// Model stats
			if turn.Model != "" {
				ms, ok := modelsMap[turn.Model]
				if !ok {
					ms = &TimeIncrementModelStats{
						Model:    turn.Model,
						Provider: turn.Provider,
					}
					modelsMap[turn.Model] = ms
				}
				ms.Turns++
				ms.Tokens += toks
				ms.CostUSD += turn.Cost
			}

			// Repo stats
			if turn.Repo != "" {
				rs, ok := reposMap[turn.Repo]
				if !ok {
					rs = &TimeIncrementRepoStats{
						Repo: turn.Repo,
					}
					reposMap[turn.Repo] = rs
				}
				rs.Turns++
				rs.Tokens += toks
				rs.CostUSD += turn.Cost
			}
		}
	}

	for path, sa := range sessionsMap {
		base := filepath.Base(path)
		id := strings.TrimSuffix(base, filepath.Ext(base))

		var mList []string
		for m := range sa.models {
			mList = append(mList, m)
		}
		sort.Strings(mList)

		var rList []string
		for r := range sa.roles {
			rList = append(rList, r)
		}
		sort.Strings(rList)

		sessToks := sa.inputTok + sa.outputTok + sa.cacheTok
		hitRate := 0.0
		if sessToks > 0 {
			hitRate = math.Round((float64(sa.cacheTok)/float64(sessToks))*1000) / 10
		}

		res.Sessions = append(res.Sessions, IncrementSessionDetail{
			ID:              id,
			Path:            path,
			Repo:            sa.repo,
			Turns:           sa.turns,
			TotalTokens:     sessToks,
			CostUSD:         math.Round(sa.costUSD*10000) / 10000,
			CacheHitRatePct: hitRate,
			Models:          mList,
			Roles:           rList,
			FirstTurn:       sa.firstTurn.Format(time.RFC3339),
			LastTurn:        sa.lastTurn.Format(time.RFC3339),
		})
	}
	sort.Slice(res.Sessions, func(i, j int) bool {
		return res.Sessions[i].TotalTokens > res.Sessions[j].TotalTokens
	})

	for _, ms := range modelsMap {
		res.Models = append(res.Models, *ms)
	}
	sort.Slice(res.Models, func(i, j int) bool {
		return res.Models[i].Tokens > res.Models[j].Tokens
	})

	for _, rs := range reposMap {
		res.Repos = append(res.Repos, *rs)
	}
	sort.Slice(res.Repos, func(i, j int) bool {
		return res.Repos[i].Tokens > res.Repos[j].Tokens
	})

	// Sample recent turns up to 50
	sort.Slice(matchingTurns, func(i, j int) bool {
		return matchingTurns[i].Timestamp.After(matchingTurns[j].Timestamp)
	})
	if len(matchingTurns) > 50 {
		matchingTurns = matchingTurns[:50]
	}
	res.RecentTurns = matchingTurns

	if res.TotalTokens > 0 {
		var cacheTok int64
		for _, s := range sessionsMap {
			cacheTok += s.cacheTok
		}
		res.CacheHitRatePct = math.Round((float64(cacheTok)/float64(res.TotalTokens))*1000) / 10
	}
	res.TotalCostUSD = math.Round(res.TotalCostUSD*10000) / 10000

	return res
}
