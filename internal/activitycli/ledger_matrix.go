package activitycli

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/agy"
	config "github.com/mschulkind-oss/tokenbadger/internal/config"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/extract"
	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/reconcile"
)

func ledgerReconcileMatrix(ctx context.Context, env ledgerEnv, p config.Profile, providerArg, windowArg, sinceArg, untilArg, reasonArg, outPath, format string, stdout io.Writer) error {
	profiles, err := resolveMatrixProfiles(providerArg)
	if err != nil {
		return usageError(err.Error())
	}

	window := reconcile.MatrixWindow(strings.ToLower(strings.TrimSpace(windowArg)))
	if window == "" {
		window = reconcile.MatrixWindowOverlap
	}
	if window != reconcile.MatrixWindowOverlap && window != reconcile.MatrixWindowAllTime {
		return usageError("ledger reconcile --window must be overlap or all_time")
	}

	if format != "table" && format != "json" {
		return usageError("ledger reconcile --format must be table or json")
	}

	goodSince, err := parseMatrixBound(sinceArg, false)
	if err != nil {
		return usageError(fmt.Sprintf("invalid --since: %v", err))
	}
	goodUntil, err := parseMatrixBound(untilArg, true)
	if err != nil {
		return usageError(fmt.Sprintf("invalid --until: %v", err))
	}
	if goodSince != nil && goodUntil != nil && goodUntil.Before(*goodSince) {
		return usageError("ledger reconcile --until must be at or after --since")
	}

	loader := newMatrixSourceLoader(ctx, env, p, singleProfileAgent(profiles))
	defer loader.close()

	matrices := make([]reconcile.ProviderMatrix, 0, len(profiles))
	for _, prof := range profiles {
		datasets := loader.datasetsForProfile(prof)
		matrices = append(matrices, reconcile.BuildProviderMatrix(reconcile.ProviderMatrixInput{
			Provider:   prof.Provider,
			Sources:    datasets,
			GoodSince:  goodSince,
			GoodUntil:  goodUntil,
			GoodReason: strings.TrimSpace(reasonArg),
		}))
	}

	payload, err := json.MarshalIndent(matrices, "", "  ")
	if err != nil {
		return runtimeError("reconcile", err)
	}
	payload = append(payload, '\n')

	if strings.TrimSpace(outPath) != "" {
		if err := writeAtomicFile(outPath, payload); err != nil {
			return runtimeError("reconcile", err)
		}
	}

	if format == "json" {
		if _, err := stdout.Write(payload); err != nil {
			return runtimeError("reconcile", err)
		}
		return nil
	}

	for i, m := range matrices {
		if i > 0 {
			if _, err := io.WriteString(stdout, "\n"); err != nil {
				return runtimeError("reconcile", err)
			}
		}
		if _, err := io.WriteString(stdout, reconcile.RenderMatrixTable(m, window)); err != nil {
			return runtimeError("reconcile", err)
		}
	}
	return nil
}

func parseMatrixBound(raw string, endOfDay bool) (*time.Time, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, nil
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		u := t.UTC()
		return &u, nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		u := t.UTC()
		return &u, nil
	}
	if t, err := time.Parse("2006-01-02", s); err == nil {
		u := t.UTC()
		if endOfDay {
			u = u.Add(23*time.Hour + 59*time.Minute + 59*time.Second)
		}
		return &u, nil
	}
	return nil, fmt.Errorf("expected RFC3339 or YYYY-MM-DD, got %q", raw)
}

func resolveMatrixProfiles(arg string) ([]reconcile.ProviderProfile, error) {
	norm := strings.ToLower(strings.TrimSpace(arg))
	all := reconcile.DefaultProviderProfiles()
	switch norm {
	case "", "all":
		return all, nil
	case "personal", "work":
		var out []reconcile.ProviderProfile
		for _, p := range all {
			if p.Setup == norm {
				out = append(out, p)
			}
		}
		return out, nil
	}

	parts := strings.Split(norm, ",")
	seen := make(map[string]bool, len(parts))
	out := make([]reconcile.ProviderProfile, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		prof, ok := reconcile.LookupProviderProfile(part)
		if !ok {
			return nil, fmt.Errorf("unknown --provider %q (expected openrouter, antigravity, openai-codex, claude, bedrock, github-copilot, personal, work, or all)", part)
		}
		if !seen[prof.Provider] {
			seen[prof.Provider] = true
			out = append(out, prof)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no providers selected")
	}
	return out, nil
}

func writeAtomicFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".matrix-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

type matrixSourceLoader struct {
	ctx                   context.Context
	profile               config.Profile
	state                 string
	agent                 string
	scanFn                func(config.Profile, string) local.Result
	skipHostAutoModeRoots bool
	db                    *sql.DB
	dbErr                 string

	scannedLocal bool
	localRes     local.Result

	scannedAGY bool
	agyRes     agy.Result
	agyErr     string

	loadedBridge bool
	bridgeMap    map[string]string
}

func singleProfileAgent(profiles []reconcile.ProviderProfile) string {
	if len(profiles) != 1 {
		return ""
	}
	switch profiles[0].Provider {
	case "antigravity":
		return "gemini"
	case "openai-codex":
		return "codex"
	case "openrouter":
		return "pi"
	default:
		return ""
	}
}

func newMatrixSourceLoader(ctx context.Context, env ledgerEnv, p config.Profile, agent string) *matrixSourceLoader {
	l := &matrixSourceLoader{
		ctx:                   ctx,
		profile:               p,
		state:                 p.StateDir,
		agent:                 agent,
		scanFn:                env.scanLocal,
		skipHostAutoModeRoots: env.skipHostAutoModeRoots,
	}
	dbPath := filepath.Join(p.StateDir, "ledger.sqlite")
	if _, err := os.Stat(dbPath); err != nil {
		l.dbErr = "ledger.sqlite not present"
		return l
	}
	dsn := fmt.Sprintf("file:%s?mode=ro&_busy_timeout=2000", dbPath)
	db, err := sql.Open("sqlite", dsn)
	if err == nil {
		if pingErr := db.PingContext(ctx); pingErr != nil {
			_ = db.Close()
			dsnImmutable := fmt.Sprintf("file:%s?mode=ro&immutable=1", dbPath)
			db2, err2 := sql.Open("sqlite", dsnImmutable)
			if err2 == nil && db2.PingContext(ctx) == nil {
				db = db2
				err = nil
			} else {
				if db2 != nil {
					_ = db2.Close()
				}
				err = pingErr
			}
		}
	}
	if err != nil {
		l.dbErr = err.Error()
		return l
	}
	l.db = db
	return l
}

func (l *matrixSourceLoader) close() {
	if l.db != nil {
		_ = l.db.Close()
	}
}

func (l *matrixSourceLoader) scanLocal() local.Result {
	if !l.scannedLocal {
		if l.scanFn != nil {
			l.localRes = l.scanFn(l.profile, l.agent)
		} else {
			l.localRes = local.Scan(local.Options{Agent: l.agent})
		}
		l.scannedLocal = true
	}
	return l.localRes
}

func (l *matrixSourceLoader) scanAGYStatusline() (agy.Result, string) {
	if !l.scannedAGY {
		l.scannedAGY = true
		paths := agy.DiscoverStatuslineLogs()
		if len(paths) == 0 {
			l.agyErr = "agy-capture statusline.jsonl not found"
		} else {
			res, err := agy.IngestFiles(paths...)
			if err != nil {
				l.agyErr = err.Error()
			} else {
				l.agyRes = res
			}
		}
	}
	return l.agyRes, l.agyErr
}

func (l *matrixSourceLoader) datasetsForProfile(prof reconcile.ProviderProfile) []reconcile.SourceDataset {
	switch prof.Provider {
	case "openrouter":
		return []reconcile.SourceDataset{
			l.openRouterProvider(),
			l.openRouterSession(),
			l.openRouterTracker(),
			l.openRouterWire(),
		}
	case "antigravity":
		return l.agyDatasets()
	case "openai-codex":
		return []reconcile.SourceDataset{
			l.codexSession(),
			l.codexTracker(),
			l.codexWire(),
			l.codexQuota(),
		}
	default:
		return l.genericWorkDatasets(prof)
	}
}

func (l *matrixSourceLoader) openRouterProvider() reconcile.SourceDataset {
	path := l.findFile("openrouter_generations.jsonl")
	if path == "" {
		return reconcile.SourceDataset{
			Code:        reconcile.SourceProvider,
			Available:   false,
			Unavailable: "openrouter_generations.jsonl not present",
			JoinKey:     "request_id",
		}
	}
	recs, err := readJSONLRecords(path, nil, func(raw matrixJSONLLine) (reconcile.MatrixRecord, bool) {
		id := firstNonEmpty(raw.ID, raw.GenerationID, raw.RequestID)
		if id == "" {
			return reconcile.MatrixRecord{}, false
		}
		ts := parseFlexibleTimestamp(raw.CreatedAt)
		if ts.IsZero() {
			ts = parseFlexibleTimestamp(raw.TS)
		}
		if !ts.IsZero() && ts.Hour() == 0 && ts.Minute() == 0 && ts.Second() == 0 && ts.Nanosecond() == 0 {
			if genTS := parseOpenRouterGenTimestamp(id); !genTS.IsZero() {
				ts = genTS
			} else if fetchedAt := parseFlexibleTimestamp(raw.FetchedAt); !fetchedAt.IsZero() && fetchedAt.Format("2006-01-02") == ts.Format("2006-01-02") {
				ts = fetchedAt
			}
		}
		return reconcile.MatrixRecord{ID: normalizeOpenRouterJoinID(id), Timestamp: ts}, true
	})
	if err != nil {
		return reconcile.SourceDataset{Code: reconcile.SourceProvider, Available: false, Unavailable: err.Error(), JoinKey: "request_id"}
	}
	return reconcile.SourceDataset{Code: reconcile.SourceProvider, Available: true, JoinKey: "request_id", Records: recs}
}

func (l *matrixSourceLoader) openRouterResponseBridge() map[string]string {
	if l.loadedBridge {
		return l.bridgeMap
	}
	l.loadedBridge = true
	l.bridgeMap = make(map[string]string)
	if l.db == nil {
		return l.bridgeMap
	}
	rows, err := l.db.QueryContext(l.ctx, `
		SELECT f.response_id, w.request_id
		FROM wire_events w
		JOIN facts f ON f.id = w.matched_fact_id
		WHERE w.request_id != ''
	`)
	if err != nil {
		return l.bridgeMap
	}
	defer rows.Close()
	for rows.Next() {
		var respID, reqID string
		if rows.Scan(&respID, &reqID) == nil {
			norm := normalizeOpenRouterJoinID(respID)
			normReq := normalizeOpenRouterJoinID(reqID)
			if norm != "" && normReq != "" {
				l.bridgeMap[norm] = normReq
			}
		}
	}
	return l.bridgeMap
}

func (l *matrixSourceLoader) openRouterSession() reconcile.SourceDataset {
	res := l.scanLocal()
	bridge := l.openRouterResponseBridge()
	var recs []reconcile.MatrixRecord
	for _, obs := range res.Observations {
		if strings.ToLower(strings.TrimSpace(obs.Provider)) != "openrouter" {
			continue
		}
		id := normalizeOpenRouterJoinID(obs.ID)
		if id == "" {
			continue
		}
		if reqID, ok := bridge[id]; ok {
			id = reqID
		}
		recs = append(recs, reconcile.MatrixRecord{ID: id, Timestamp: obs.Time.UTC()})
	}
	recs = append(recs, l.openRouterAutoModeRecords(bridge)...)
	return reconcile.SourceDataset{Code: reconcile.SourceSession, Available: true, JoinKey: "request_id", Records: recs}
}

func (l *matrixSourceLoader) openRouterAutoModeRecords(bridge map[string]string) []reconcile.MatrixRecord {
	paths := l.discoverPiAutoModeFiles()
	var recs []reconcile.MatrixRecord
	for _, path := range paths {
		recap := isPiRecapFile(filepath.Base(path))
		sessionID := sessionIDFromAutoModePath(path)
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 64*1024), 8*1024*1024)
		for sc.Scan() {
			line := bytes.TrimSpace(sc.Bytes())
			if len(line) == 0 {
				continue
			}
			var parsed event.Line
			if recap {
				parsed = extract.PiRecapLine(event.FileContext{
					Harness: event.Pi,
					Session: sessionID,
					Source:  event.SourceRecap,
				}, line)
			} else {
				parsed = extract.PiAutoModeLine(event.FileContext{
					Harness: event.Pi,
					Session: sessionID,
					Source:  event.SourceAutoMode,
				}, line)
			}
			if parsed.Header != nil && parsed.Header.Session != "" {
				sessionID = parsed.Header.Session
			}
			for _, resp := range parsed.Responses {
				norm := normalizeOpenRouterJoinID(resp.ID)
				if norm == "" {
					continue
				}
				id := norm
				reqID, bridged := bridge[norm]
				if bridged {
					id = reqID
				}
				if !bridged && !strings.Contains(strings.ToLower(resp.Model), "openrouter") && !strings.EqualFold(resp.OtherProvider, "openrouter") {
					continue
				}
				recs = append(recs, reconcile.MatrixRecord{ID: id, Timestamp: resp.At.UTC()})
			}
		}
		_ = f.Close()
	}
	return recs
}

func isPiRecapFile(name string) bool {
	return strings.HasSuffix(name, ".recap-usage.jsonl")
}

func isPiAutoModeFile(name string) bool {
	return strings.HasSuffix(name, "-pi-automode.jsonl") || strings.HasSuffix(name, ".automode.jsonl") || isPiRecapFile(name)
}

func sessionIDFromAutoModePath(path string) string {
	base := filepath.Base(path)
	base = strings.TrimSuffix(base, ".jsonl.recap-usage.jsonl")
	base = strings.TrimSuffix(base, ".recap-usage.jsonl")
	base = strings.TrimSuffix(base, "-pi-automode.jsonl")
	base = strings.TrimSuffix(base, ".automode.jsonl")
	if idx := strings.LastIndexByte(base, '_'); idx >= 0 && idx+1 < len(base) {
		return base[idx+1:]
	}
	return base
}

func (l *matrixSourceLoader) discoverPiAutoModeFiles() []string {
	var roots []string
	roots = append(roots, l.profile.NativeRoots["pi"]...)
	for _, ws := range l.profile.Workspaces {
		if ws == "" {
			continue
		}
		roots = append(roots,
			filepath.Join(ws, ".yolo", "home", "pi", "agent", "sessions"),
			filepath.Join(ws, ".yolo", "unified-home", ".pi", "agent", "sessions"),
		)
		if matches, err := filepath.Glob(filepath.Join(ws, ".yolo", "setups", "*", "home", "pi", "agent", "sessions")); err == nil {
			roots = append(roots, matches...)
		}
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		roots = append(roots, filepath.Join(home, ".pi", "agent", "sessions"))
	}
	if !l.skipHostAutoModeRoots {
		roots = append(roots, "/ctx/.pi/agent/sessions")
		cfg := config.DefaultUserConfig()
		if cfgPath, err := config.DefaultConfigPath(); err == nil {
			if loaded, err := config.LoadUserConfig(cfgPath); err == nil {
				cfg = loaded
			}
		}
		for _, root := range config.ExistingSessionRoots(config.ResolveSessionRoots(cfg)) {
			roots = append(roots,
				filepath.Join(root, ".pi", "agent", "sessions"),
				filepath.Join(root, "pi", "agent", "sessions"),
			)
			if filepath.Base(root) == "sessions" {
				roots = append(roots, root)
			}
		}
	}

	var seenFiles []os.FileInfo
	var out []string
	for _, root := range roots {
		info, err := os.Stat(root)
		if err != nil || !info.IsDir() {
			continue
		}
		_ = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() || !isPiAutoModeFile(entry.Name()) {
				return nil
			}
			fi, statErr := os.Stat(path)
			if statErr != nil || fi.IsDir() {
				return nil
			}
			for _, prev := range seenFiles {
				if os.SameFile(prev, fi) {
					return nil
				}
			}
			seenFiles = append(seenFiles, fi)
			out = append(out, path)
			return nil
		})
	}
	return out
}

func (l *matrixSourceLoader) openRouterTracker() reconcile.SourceDataset {
	if l.db == nil {
		return reconcile.SourceDataset{Code: reconcile.SourceTracker, Available: false, Unavailable: l.dbErr, JoinKey: "request_id"}
	}
	rows, err := l.db.QueryContext(l.ctx, `
		SELECT f.response_id, COALESCE(f.at_ms, 0), COALESCE(w.request_id, '')
		FROM facts f
		LEFT JOIN wire_events w ON w.matched_fact_id = f.id
		WHERE f.other_provider = 'openrouter'
		   OR f.route = 'openrouter'
		   OR f.model LIKE 'openrouter/%'
		   OR f.response_id LIKE 'gen-%'
		   OR w.provider = 'openrouter'
	`)
	if err != nil {
		return reconcile.SourceDataset{Code: reconcile.SourceTracker, Available: false, Unavailable: err.Error(), JoinKey: "request_id"}
	}
	defer rows.Close()

	var recs []reconcile.MatrixRecord
	for rows.Next() {
		var respID, reqID string
		var atMs int64
		if err := rows.Scan(&respID, &atMs, &reqID); err != nil {
			return reconcile.SourceDataset{Code: reconcile.SourceTracker, Available: false, Unavailable: err.Error(), JoinKey: "request_id"}
		}
		id := normalizeOpenRouterJoinID(reqID)
		if id == "" {
			id = normalizeOpenRouterJoinID(respID)
		}
		if id == "" {
			continue
		}
		var ts time.Time
		if atMs > 0 {
			ts = time.UnixMilli(atMs).UTC()
		}
		recs = append(recs, reconcile.MatrixRecord{ID: id, Timestamp: ts})
	}
	return reconcile.SourceDataset{Code: reconcile.SourceTracker, Available: true, JoinKey: "request_id", Records: recs}
}

func (l *matrixSourceLoader) openRouterWire() reconcile.SourceDataset {
	path := l.findFile("wire-usage.jsonl")
	var recs []reconcile.MatrixRecord
	if path != "" {
		fileRecs, err := readJSONLRecords(path, []byte("openrouter"), func(raw matrixJSONLLine) (reconcile.MatrixRecord, bool) {
			prov := strings.ToLower(strings.TrimSpace(raw.Provider))
			if prov != "openrouter" {
				return reconcile.MatrixRecord{}, false
			}
			id := normalizeOpenRouterJoinID(raw.RequestID)
			if id == "" {
				return reconcile.MatrixRecord{}, false
			}
			ts := parseFlexibleTimestamp(raw.TS)
			if ts.IsZero() {
				ts = parseFlexibleTimestamp(raw.AtMs)
			}
			return reconcile.MatrixRecord{ID: id, Timestamp: ts}, true
		})
		if err == nil {
			recs = append(recs, fileRecs...)
		}
	}
	if len(recs) == 0 && l.db != nil {
		rows, err := l.db.QueryContext(l.ctx, `
			SELECT request_id, at_ms
			FROM wire_events
			WHERE provider = 'openrouter' AND request_id != ''
		`)
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				var id string
				var atMs int64
				if rows.Scan(&id, &atMs) == nil {
					if norm := normalizeOpenRouterJoinID(id); norm != "" {
						recs = append(recs, reconcile.MatrixRecord{ID: norm, Timestamp: time.UnixMilli(atMs).UTC()})
					}
				}
			}
		}
	}
	if path == "" && len(recs) == 0 {
		return reconcile.SourceDataset{Code: reconcile.SourceWire, Available: false, Unavailable: "wire-usage.jsonl not present", JoinKey: "request_id"}
	}
	return reconcile.SourceDataset{Code: reconcile.SourceWire, Available: true, JoinKey: "request_id", Records: recs}
}

func (l *matrixSourceLoader) agyDatasets() []reconcile.SourceDataset {
	edgeRecs, hasEdges := l.agyQuotaEdges()
	if hasEdges {
		res := l.scanLocal()
		var sRecs []reconcile.MatrixRecord
		for _, obs := range res.Observations {
			if obs.SourceKind != "gemini_antigravity_brain" || obs.Time.IsZero() {
				continue
			}
			ts := obs.Time.UTC()
			sRecs = append(sRecs, reconcile.MatrixRecord{ID: ts.Format("2006-01-02"), Timestamp: ts})
		}

		qRecs := append([]reconcile.MatrixRecord{}, edgeRecs...)
		if agyRes, errMsg := l.scanAGYStatusline(); errMsg == "" {
			for _, obs := range agyRes.RawObservations {
				if obs.ObservedAt == nil || obs.ObservedAt.IsZero() {
					continue
				}
				ts := obs.ObservedAt.UTC()
				qRecs = append(qRecs, reconcile.MatrixRecord{ID: ts.Format("2006-01-02"), Timestamp: ts})
			}
		}

		return []reconcile.SourceDataset{
			{Code: reconcile.SourceSession, Available: true, JoinKey: "session_day", Records: sRecs},
			l.agyTracker("session_day"),
			l.agyWire("session_day"),
			{Code: reconcile.SourceQuota, Available: true, JoinKey: "session_day", Records: qRecs},
		}
	}

	return []reconcile.SourceDataset{
		l.agySession(),
		l.agyTracker("conversation_id"),
		l.agyWire("conversation_id"),
		l.agyQuota(),
	}
}

func (l *matrixSourceLoader) agyWire(joinKey string) reconcile.SourceDataset {
	path := l.findFile("wire-usage.jsonl")
	if path == "" {
		return reconcile.SourceDataset{Code: reconcile.SourceWire, Available: false, Unavailable: "wire-usage.jsonl not present", JoinKey: joinKey}
	}
	recs, err := readJSONLRecords(path, []byte("antigravity"), func(raw matrixJSONLLine) (reconcile.MatrixRecord, bool) {
		prov := strings.ToLower(strings.TrimSpace(raw.Provider))
		if prov != "antigravity" && prov != "agy" {
			return reconcile.MatrixRecord{}, false
		}
		ts := firstNonZeroTimestamp(raw.AtMs, raw.TS, raw.Timestamp, raw.ObservedAt)
		if ts.IsZero() {
			return reconcile.MatrixRecord{}, false
		}
		id := ts.UTC().Format("2006-01-02")
		if joinKey == "conversation_id" && strings.TrimSpace(raw.RequestID) != "" {
			id = strings.TrimSpace(raw.RequestID)
		}
		return reconcile.MatrixRecord{ID: id, Timestamp: ts.UTC()}, true
	})
	if err != nil {
		return reconcile.SourceDataset{Code: reconcile.SourceWire, Available: false, Unavailable: err.Error(), JoinKey: joinKey}
	}
	return reconcile.SourceDataset{Code: reconcile.SourceWire, Available: true, JoinKey: joinKey, Records: recs}
}

func (l *matrixSourceLoader) agyTracker(joinKey string) reconcile.SourceDataset {
	if l.db == nil {
		return reconcile.SourceDataset{Code: reconcile.SourceTracker, Available: false, Unavailable: l.dbErr, JoinKey: joinKey}
	}
	rows, err := l.db.QueryContext(l.ctx, `
		SELECT r.session_id, COALESCE(f.at_ms, 0)
		FROM facts f
		JOIN runs r ON r.id = f.run_id
		WHERE f.harness = 'antigravity' OR f.other_provider = 'antigravity'
	`)
	if err != nil {
		return reconcile.SourceDataset{Code: reconcile.SourceTracker, Available: false, Unavailable: err.Error(), JoinKey: joinKey}
	}
	defer rows.Close()

	var recs []reconcile.MatrixRecord
	for rows.Next() {
		var sessionID string
		var atMs int64
		if err := rows.Scan(&sessionID, &atMs); err != nil {
			return reconcile.SourceDataset{Code: reconcile.SourceTracker, Available: false, Unavailable: err.Error(), JoinKey: joinKey}
		}
		var ts time.Time
		if atMs > 0 {
			ts = time.UnixMilli(atMs).UTC()
		}
		id := strings.TrimSpace(sessionID)
		if joinKey == "session_day" {
			if ts.IsZero() {
				continue
			}
			id = ts.Format("2006-01-02")
		}
		if id == "" {
			continue
		}
		recs = append(recs, reconcile.MatrixRecord{ID: id, Timestamp: ts})
	}
	return reconcile.SourceDataset{Code: reconcile.SourceTracker, Available: true, JoinKey: joinKey, Records: recs}
}

func (l *matrixSourceLoader) agyQuotaEdges() ([]reconcile.MatrixRecord, bool) {
	edgesPath := l.findFile("quota_edges.jsonl")
	if edgesPath == "" {
		return nil, false
	}
	recs, err := readJSONLRecords(edgesPath, []byte("antigravity"), func(raw matrixJSONLLine) (reconcile.MatrixRecord, bool) {
		plan := strings.ToLower(strings.TrimSpace(raw.Plan))
		prov := strings.ToLower(strings.TrimSpace(raw.Provider))
		if !strings.Contains(plan, "antigravity") && !strings.Contains(prov, "antigravity") {
			return reconcile.MatrixRecord{}, false
		}
		ts := firstNonZeroTimestamp(raw.EndTime, raw.StartTime, raw.Timestamp, raw.TS, raw.ObservedAt)
		if ts.IsZero() {
			return reconcile.MatrixRecord{}, false
		}
		return reconcile.MatrixRecord{ID: ts.UTC().Format("2006-01-02"), Timestamp: ts.UTC()}, true
	})
	if err != nil || len(recs) == 0 {
		return nil, false
	}
	return recs, true
}

func (l *matrixSourceLoader) agySession() reconcile.SourceDataset {
	res := l.scanLocal()
	var recs []reconcile.MatrixRecord
	for _, obs := range res.Observations {
		if obs.SourceKind != "gemini_antigravity_brain" {
			continue
		}
		id := strings.TrimSpace(obs.Session)
		if id == "" {
			id = strings.TrimSpace(obs.ID)
		}
		if id == "" {
			continue
		}
		recs = append(recs, reconcile.MatrixRecord{ID: id, Timestamp: obs.Time.UTC()})
	}
	return reconcile.SourceDataset{Code: reconcile.SourceSession, Available: true, JoinKey: "conversation_id", Records: recs}
}

func (l *matrixSourceLoader) agyQuota() reconcile.SourceDataset {
	res, errMsg := l.scanAGYStatusline()
	if errMsg != "" {
		return reconcile.SourceDataset{Code: reconcile.SourceQuota, Available: false, Unavailable: errMsg, JoinKey: "conversation_id"}
	}
	var recs []reconcile.MatrixRecord
	for _, obs := range res.RawObservations {
		id := strings.TrimSpace(obs.ConversationID)
		if id == "" {
			continue
		}
		var ts time.Time
		if obs.ObservedAt != nil {
			ts = obs.ObservedAt.UTC()
		}
		recs = append(recs, reconcile.MatrixRecord{ID: id, Timestamp: ts})
	}
	return reconcile.SourceDataset{Code: reconcile.SourceQuota, Available: true, JoinKey: "conversation_id", Records: recs}
}

func (l *matrixSourceLoader) codexSession() reconcile.SourceDataset {
	res := l.scanLocal()
	var recs []reconcile.MatrixRecord
	for _, obs := range res.Observations {
		agent := strings.ToLower(strings.TrimSpace(obs.Agent))
		if agent != "codex" && !strings.Contains(strings.ToLower(obs.SourceKind), "codex") {
			continue
		}
		if obs.Time.IsZero() {
			continue
		}
		day := obs.Time.UTC().Format("2006-01-02")
		recs = append(recs, reconcile.MatrixRecord{ID: day, Timestamp: obs.Time.UTC()})
	}
	return reconcile.SourceDataset{Code: reconcile.SourceSession, Available: true, JoinKey: "session_day", Records: recs}
}

func (l *matrixSourceLoader) codexTracker() reconcile.SourceDataset {
	if l.db == nil {
		return reconcile.SourceDataset{Code: reconcile.SourceTracker, Available: false, Unavailable: l.dbErr, JoinKey: "session_day"}
	}
	rows, err := l.db.QueryContext(l.ctx, `
		SELECT COALESCE(at_ms, 0)
		FROM facts
		WHERE harness = 'codex' OR other_provider IN ('openai', 'openai-codex', 'codex')
	`)
	if err != nil {
		return reconcile.SourceDataset{Code: reconcile.SourceTracker, Available: false, Unavailable: err.Error(), JoinKey: "session_day"}
	}
	defer rows.Close()

	var recs []reconcile.MatrixRecord
	for rows.Next() {
		var atMs int64
		if rows.Scan(&atMs) == nil && atMs > 0 {
			ts := time.UnixMilli(atMs).UTC()
			recs = append(recs, reconcile.MatrixRecord{ID: ts.Format("2006-01-02"), Timestamp: ts})
		}
	}
	return reconcile.SourceDataset{Code: reconcile.SourceTracker, Available: true, JoinKey: "session_day", Records: recs}
}

func (l *matrixSourceLoader) codexWire() reconcile.SourceDataset {
	path := l.findFile("wire-usage.jsonl")
	if path == "" {
		return reconcile.SourceDataset{Code: reconcile.SourceWire, Available: false, Unavailable: "wire-usage.jsonl not present", JoinKey: "session_day"}
	}
	recs, err := readJSONLRecords(path, nil, func(raw matrixJSONLLine) (reconcile.MatrixRecord, bool) {
		prov := strings.ToLower(strings.TrimSpace(raw.Provider))
		if prov != "openai" && prov != "openai-codex" && prov != "codex" && prov != "chatgpt" {
			return reconcile.MatrixRecord{}, false
		}
		ts := parseFlexibleTimestamp(raw.TS)
		if ts.IsZero() {
			return reconcile.MatrixRecord{}, false
		}
		return reconcile.MatrixRecord{ID: ts.UTC().Format("2006-01-02"), Timestamp: ts.UTC()}, true
	})
	if err != nil {
		return reconcile.SourceDataset{Code: reconcile.SourceWire, Available: false, Unavailable: err.Error(), JoinKey: "session_day"}
	}
	return reconcile.SourceDataset{Code: reconcile.SourceWire, Available: true, JoinKey: "session_day", Records: recs}
}

func (l *matrixSourceLoader) codexQuota() reconcile.SourceDataset {
	if edgesPath := l.findFile("quota_edges.jsonl"); edgesPath != "" {
		recs, err := readJSONLRecords(edgesPath, []byte("codex"), func(raw matrixJSONLLine) (reconcile.MatrixRecord, bool) {
			plan := strings.ToLower(strings.TrimSpace(raw.Plan))
			prov := strings.ToLower(strings.TrimSpace(raw.Provider))
			if !strings.Contains(plan, "codex") && !strings.Contains(prov, "codex") {
				return reconcile.MatrixRecord{}, false
			}
			ts := firstNonZeroTimestamp(raw.EndTime, raw.StartTime, raw.Timestamp, raw.TS, raw.ObservedAt)
			if ts.IsZero() {
				return reconcile.MatrixRecord{}, false
			}
			return reconcile.MatrixRecord{ID: ts.UTC().Format("2006-01-02"), Timestamp: ts.UTC()}, true
		})
		if err != nil {
			return reconcile.SourceDataset{Code: reconcile.SourceQuota, Available: false, Unavailable: err.Error(), JoinKey: "session_day"}
		}
		return reconcile.SourceDataset{Code: reconcile.SourceQuota, Available: true, JoinKey: "session_day", Records: recs}
	}

	path := l.findFile("quota_telemetry.jsonl")
	if path == "" {
		return reconcile.SourceDataset{Code: reconcile.SourceQuota, Available: false, Unavailable: "quota_edges.jsonl / quota_telemetry.jsonl not present", JoinKey: "session_day"}
	}
	recs, err := readJSONLRecords(path, []byte("codex"), func(raw matrixJSONLLine) (reconcile.MatrixRecord, bool) {
		prov := strings.ToLower(strings.TrimSpace(raw.Provider))
		plan := strings.ToLower(strings.TrimSpace(raw.Plan))
		if prov != "codex" && prov != "openai-codex" && !strings.Contains(plan, "codex") {
			return reconcile.MatrixRecord{}, false
		}
		ts := firstNonZeroTimestamp(raw.Timestamp, raw.TS, raw.ObservedAt)
		if ts.IsZero() {
			return reconcile.MatrixRecord{}, false
		}
		return reconcile.MatrixRecord{ID: ts.UTC().Format("2006-01-02"), Timestamp: ts.UTC()}, true
	})
	if err != nil {
		return reconcile.SourceDataset{Code: reconcile.SourceQuota, Available: false, Unavailable: err.Error(), JoinKey: "session_day"}
	}
	return reconcile.SourceDataset{Code: reconcile.SourceQuota, Available: true, JoinKey: "session_day", Records: recs}
}

func (l *matrixSourceLoader) genericWorkDatasets(prof reconcile.ProviderProfile) []reconcile.SourceDataset {
	out := make([]reconcile.SourceDataset, 0, len(prof.Sources))
	for _, code := range prof.Sources {
		out = append(out, reconcile.SourceDataset{
			Code:        code,
			Available:   false,
			Unavailable: fmt.Sprintf("%s setup source not configured in this environment", prof.Setup),
			JoinKey:     prof.PrimaryJoinKey,
		})
	}
	return out
}

func (l *matrixSourceLoader) findFile(name string) string {
	candidates := []string{
		filepath.Join(l.state, name),
		filepath.Join(l.state, "quota", name),
	}
	if extra := strings.TrimSpace(os.Getenv("TOKENBADGER_EXTRA_DATA_DIR")); extra != "" {
		candidates = append(candidates, filepath.Join(extra, name))
	}
	for _, c := range candidates {
		if info, err := os.Stat(c); err == nil && !info.IsDir() {
			return c
		}
	}
	return ""
}

type matrixJSONLLine struct {
	ID           string `json:"id"`
	GenerationID string `json:"generation_id"`
	RequestID    string `json:"request_id"`
	Provider     string `json:"provider"`
	Plan         string `json:"plan"`
	CreatedAt    any    `json:"created_at"`
	FetchedAt    any    `json:"fetched_at"`
	Timestamp    any    `json:"timestamp"`
	StartTime    any    `json:"start_time"`
	EndTime      any    `json:"end_time"`
	TS           any    `json:"ts"`
	AtMs         any    `json:"at_ms"`
	ObservedAt   any    `json:"observed_at"`
}

func normalizeOpenRouterJoinID(id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return ""
	}
	if strings.HasPrefix(id, "h1:") {
		if idx := strings.IndexByte(id, '/'); idx > 0 {
			return id[:idx]
		}
		return id
	}
	if strings.HasPrefix(id, "gen-") {
		if idx := strings.IndexByte(id, '/'); idx > 0 {
			id = id[:idx]
		}
		return local.ProtectedIdentity(id)
	}
	return local.ProtectedIdentity(strings.ReplaceAll(id, "/", ":"))
}

func parseOpenRouterGenTimestamp(id string) time.Time {
	if !strings.HasPrefix(id, "gen-") {
		return time.Time{}
	}
	rest := strings.TrimPrefix(id, "gen-")
	idx := strings.IndexByte(rest, '-')
	if idx <= 0 {
		return time.Time{}
	}
	sec, err := strconv.ParseInt(rest[:idx], 10, 64)
	if err != nil || sec < 1700000000 || sec > 2100000000 {
		return time.Time{}
	}
	return time.Unix(sec, 0).UTC()
}

func firstNonZeroTimestamp(vals ...any) time.Time {
	for _, v := range vals {
		if ts := parseFlexibleTimestamp(v); !ts.IsZero() {
			return ts
		}
	}
	return time.Time{}
}

func readJSONLRecords(path string, needle []byte, parse func(matrixJSONLLine) (reconcile.MatrixRecord, bool)) ([]reconcile.MatrixRecord, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 8*1024*1024)
	var out []reconcile.MatrixRecord
	for sc.Scan() {
		lineBytes := bytes.TrimSpace(sc.Bytes())
		if len(lineBytes) == 0 {
			continue
		}
		if len(needle) > 0 && !bytes.Contains(bytes.ToLower(lineBytes), needle) {
			continue
		}
		var raw matrixJSONLLine
		if err := json.Unmarshal(lineBytes, &raw); err != nil {
			continue
		}
		if rec, ok := parse(raw); ok {
			out = append(out, rec)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func firstNonEmpty(vals ...string) string {
	for _, s := range vals {
		s = strings.TrimSpace(s)
		if s != "" {
			return s
		}
	}
	return ""
}

func parseFlexibleTimestamp(v any) time.Time {
	switch t := v.(type) {
	case string:
		s := strings.TrimSpace(t)
		if s == "" {
			return time.Time{}
		}
		for _, layout := range []string{
			time.RFC3339Nano,
			time.RFC3339,
			"2006-01-02 15:04:05.999999-07:00",
			"2006-01-02 15:04:05-07:00",
			"2006-01-02 15:04:05",
		} {
			if parsed, err := time.Parse(layout, s); err == nil {
				return parsed.UTC()
			}
		}
		if ms, err := strconv.ParseInt(s, 10, 64); err == nil && ms > 0 {
			if ms > 1e12 {
				return time.UnixMilli(ms).UTC()
			}
			return time.Unix(ms, 0).UTC()
		}
	case float64:
		if t > 1e12 {
			return time.UnixMilli(int64(t)).UTC()
		}
		if t > 0 {
			return time.Unix(int64(t), 0).UTC()
		}
	}
	return time.Time{}
}
