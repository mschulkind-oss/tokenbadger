package spend

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"sort"
	"sync"
	"time"
)

type observation struct {
	Path    string
	Offset  int64
	Key, FP string
	Event   Event
}
type parseJob struct {
	Source source
	Old    *source
	Full   bool
	Limits AdvanceOptions
}
type parseResult struct {
	Source       source
	Reset        bool
	Observations []observation
	Diagnostics  []Diagnostic
	Stats        ScanStats
	Err          error
}

func checkpoint(f *os.File, cursor int64, stats *ScanStats) (string, error) {
	n := min(cursor, int64(4096))
	a, b := make([]byte, n), make([]byte, n)
	if _, err := f.ReadAt(a, 0); err != nil && err != io.EOF {
		return "", err
	}
	if _, err := f.ReadAt(b, max(0, cursor-4096)); err != nil && err != io.EOF {
		return "", err
	}
	stats.CheckpointBytes += 2 * n
	h := sha256.New()
	h.Write(a)
	h.Write(b)
	return hex.EncodeToString(h.Sum(nil)), nil
}
func parseSource(ctx context.Context, j parseJob) parseResult {
	r := parseResult{Source: j.Source, Stats: ScanStats{FilesOpened: 1, FilesScanned: 1}, Diagnostics: []Diagnostic{}}
	s := &r.Source
	f, err := os.Open(sourceReadPath(*s))
	if err != nil {
		r.Err = fmt.Errorf("unreadable-source")
		return r
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || metadataOf(st) != s.Meta || canonical(sourceReadPath(*s)) != sourceReadPath(*s) {
		r.Err = fmt.Errorf("source-changed-during-scan")
		return r
	}
	reset := j.Full || j.Old == nil
	s.Header = map[string]any{}
	if j.Old != nil {
		old := j.Old
		reset = reset || (j.Limits.MaxLines > 0 && s.Agent == "pi" && old.EvidenceVersion < 1) || s.Agent != old.Agent || s.Meta.Dev != old.Meta.Dev || s.Meta.Inode != old.Meta.Inode || s.Meta.Size < old.Meta.Size || (s.Meta.Size <= old.Meta.Size && (s.Meta.Mtime != old.Meta.Mtime || s.Meta.Ctime != old.Meta.Ctime))
		if !reset {
			cp, err := checkpoint(f, old.Cursor, &r.Stats)
			r.Stats.FilesHashed = 1
			if err != nil {
				r.Err = fmt.Errorf("unreadable-source")
				return r
			}
			reset = cp != old.Checkpoint
		}
		if !reset {
			s.Cursor = old.Cursor
			s.Header = old.Header
			s.Discarding, s.DiscardOffset = old.Discarding, old.DiscardOffset
		}
	}
	r.Reset = reset
	s.EvidenceVersion = 1
	if j.Old != nil && j.Old.EvidenceVersion < 1 && s.Agent == "pi" && j.Limits.MaxLines > 0 {
		r.Diagnostics = append(r.Diagnostics, Diagnostic{Code: "client-evidence-upgrade", Path: s.Path})
	}
	if reset {
		s.Cursor = 0
	}
	start := s.Cursor
	if _, err = f.Seek(start, 0); err != nil {
		r.Err = fmt.Errorf("unreadable-source")
		return r
	}
	maxBytes, maxLines, maxFrame := parseLimits(j)
	reader := bufio.NewReaderSize(io.LimitReader(f, min(s.Meta.Size-start, maxBytes)), 32*1024)
	for {
		if err = ctx.Err(); err != nil {
			r.Err = err
			return r
		}
		offset := s.Cursor
		if r.Stats.LinesRead >= maxLines || r.Stats.BytesRead >= maxBytes {
			break
		}
		line, length, complete, oversized, readErr := readFrame(ctx, reader, maxFrame, s.Discarding)
		r.Stats.BytesRead += length
		if readErr != nil {
			r.Err = readErr
			return r
		}
		if length == 0 {
			break
		}
		if !complete {
			if offset+length < s.Meta.Size {
				if offset == start || s.Discarding {
					if !s.Discarding {
						s.DiscardOffset = offset
						r.Diagnostics = append(r.Diagnostics, Diagnostic{Code: "oversized-line", Path: s.Path, Offset: offset})
					}
					s.Discarding = true
					s.Cursor += length
				}
			} else if s.Discarding {
				s.Cursor += length
				s.IncompleteTail = true
				r.Diagnostics = append(r.Diagnostics, Diagnostic{Code: "incomplete-tail", Path: s.Path, Offset: s.DiscardOffset})
			} else {
				s.IncompleteTail = true
				r.Diagnostics = append(r.Diagnostics, Diagnostic{Code: "incomplete-tail", Path: s.Path, Offset: offset})
			}
			break
		}
		s.Cursor += length
		r.Stats.LinesRead++
		r.Stats.NewLines++
		if oversized || s.Discarding {
			if s.Discarding {
				offset = s.DiscardOffset
			}
			s.Discarding = false
			r.Diagnostics = append(r.Diagnostics, Diagnostic{Code: "oversized-line", Path: s.Path, Offset: offset})
			continue
		}
		row, err := parseRow(line)
		if err != nil {
			r.Diagnostics = append(r.Diagnostics, Diagnostic{Code: "malformed-line", Path: s.Path, Offset: offset})
			continue
		}
		if s.Agent == "pi" && row["type"] == "session" {
			s.Header = map[string]any{}
			for _, k := range []string{"id", "cwd", "parentSession"} {
				if v := meta(row[k]); v != nil {
					s.Header[k] = *v
				}
			}
			v := count(row["version"])
			if v == nil || *v < 1 || *v > 3 {
				r.Diagnostics = append(r.Diagnostics, Diagnostic{Code: "unsupported-session-version", Path: s.Path, Offset: offset})
			}
			continue
		}
		if ev := extract(row, s.Agent, s.Header); ev != nil {
			r.Observations = append(r.Observations, observation{Path: s.Path, Offset: offset, Key: primaryKey(*ev, s.Path, offset), FP: fingerprint(*ev), Event: *ev})
			for _, w := range ev.Warnings {
				r.Diagnostics = append(r.Diagnostics, Diagnostic{Code: w, Path: s.Path, Offset: offset})
			}
		}
		if readErr != nil {
			if readErr != io.EOF {
				r.Err = fmt.Errorf("unreadable-source")
				return r
			}
			break
		}
	}
	s.Checkpoint, err = checkpoint(f, s.Cursor, &r.Stats)
	r.Stats.FilesHashed = 1
	if err != nil {
		r.Err = fmt.Errorf("unreadable-source")
		return r
	}
	after, err := f.Stat()
	if err != nil || metadataOf(after) != s.Meta {
		r.Err = fmt.Errorf("source-changed-during-scan")
	} else {
		r.Stats.committedBytes = s.Cursor - start
	}
	return r
}
func mergeStats(a *ScanStats, b ScanStats) {
	a.FilesOpened += b.FilesOpened
	a.FilesScanned += b.FilesScanned
	a.FilesHashed += b.FilesHashed
	a.CheckpointBytes += b.CheckpointBytes
	a.BytesRead += b.BytesRead
	a.LinesRead += b.LinesRead
	a.NewLines += b.NewLines
}
func (e *Engine) Update(ctx context.Context, cfg SourceConfig, full bool) (ScanStats, error) {
	return e.update(ctx, cfg, full, AdvanceOptions{})
}
func (e *Engine) update(ctx context.Context, cfg SourceConfig, full bool, limits AdvanceOptions) (ScanStats, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	stats := ScanStats{bounded: limits.MaxLines > 0, metadataPairs: map[joinKey]bool{}, metadataRequests: map[string]bool{}, Warnings: []Diagnostic{}, PhaseDurations: map[string]float64{}}
	started := time.Now()
	finishTransaction := tracePhase(limits, "transaction")
	defer finishTransaction()
	err := e.transaction(ctx, func(tx sqlRunner) error {
		var pricingQuery string
		err := tx.QueryRowContext(ctx, "SELECT value FROM settings WHERE key='pricing_query'").Scan(&pricingQuery)
		if err != nil && err.Error() != "sql: no rows in result set" {
			return err
		}
		if pricingQuery == "" {
			catalog, err := loadCatalog(nil)
			if err != nil {
				return err
			}
			if err = ensureGeneration(ctx, tx, ReportQuery{Mode: "best_available"}, catalog); err != nil {
				return err
			}
		}
		old, err := loadSources(ctx, tx)
		if err != nil {
			return err
		}
		baseline := make(map[string]source, len(old))
		for p, src := range old {
			baseline[p] = src
		}
		begin := time.Now()
		finishDiscovery := tracePhase(limits, "discovery")
		d, err := e.discover(ctx, tx, cfg, &stats)
		finishDiscovery()
		trace(limits, TraceEvent{Event: "discovery.diagnostics", Stats: &ScanStats{Warnings: append(append([]Diagnostic(nil), d.Warnings...), d.MetadataWarnings...)}, Err: err})
		if err != nil {
			return err
		}
		if err = retainSourceIdentities(ctx, tx, &d, old); err != nil {
			return err
		}
		if limits.MaxLines > 0 {
			j, handled, replacementErr := maybeReplacement(ctx, tx, d, old)
			if replacementErr != nil {
				return replacementErr
			}
			if handled {
				finishReplacement := tracePhase(limits, "replacement")
				defer finishReplacement()
				return e.replacementStep(ctx, tx, &j, d, old, limits, &stats)
			}
			if j.Suspended {
				if err := deferSuspendedRewrites(ctx, tx, &d, old); err != nil {
					return err
				}
			}
		}
		finishMetadata := tracePhase(limits, "metadata")
		metadataErr := e.updateClaudeMetadata(ctx, tx, &d, full, &stats, limits)
		finishMetadata()
		if metadataErr != nil {
			return metadataErr
		}
		stats.PhaseDurations["discovery"] = float64(time.Since(begin).Microseconds()) / 1000
		changedAttribution := false
		var oldSettings string
		_ = tx.QueryRowContext(ctx, "SELECT value FROM settings WHERE key='attribution'").Scan(&oldSettings)
		attr := encode(struct {
			Repositories []string
			PathMaps     map[string]string
		}{d.Repositories, cfg.PathMaps})
		changedAttribution = oldSettings != attr
		var priorSelection string
		if err = tx.QueryRowContext(ctx, "SELECT value FROM settings WHERE key='selection_version'").Scan(&priorSelection); err != nil && err.Error() != "sql: no rows in result set" {
			return err
		}
		reselectAll := changedAttribution || priorSelection != encode(selectionVersion)
		keys, fps := map[string]bool{}, map[string]bool{}
		seededPaths := map[string]bool{}
		seedSource := func(path string) error {
			seededPaths[path] = true
			if limits.MaxLines > 0 && len(keys)+len(fps) >= 2*limits.MaxLines {
				return deferReplacementPath(ctx, tx, old[path])
			}
			query := "SELECT primary_key,fingerprint FROM observations WHERE path=?"
			args := []any{path}
			if limits.MaxLines > 0 {
				query += " LIMIT ?"
				args = append(args, limits.MaxLines+1)
			}
			rows, err := tx.QueryContext(ctx, query, args...)
			if err != nil {
				return err
			}
			defer rows.Close()
			count := 0
			for rows.Next() {
				count++
				if limits.MaxLines > 0 && count > limits.MaxLines {
					rows.Close()
					return deferReplacementPath(ctx, tx, old[path])
				}
				var k, f string
				if err = rows.Scan(&k, &f); err != nil {
					return err
				}
				keys[k] = true
				if f != "" {
					fps[f] = true
				}
			}
			return rows.Err()
		}
		present := map[string]bool{}
		for _, src := range d.Sources {
			present[src.Path] = true
		}
		physicalOld := map[[2]int64]source{}
		oldPaths := make([]string, 0, len(old))
		for p := range old {
			oldPaths = append(oldPaths, p)
		}
		sort.Strings(oldPaths)
		for _, p := range oldPaths {
			src := old[p]
			if !present[p] {
				physicalOld[[2]int64{src.Meta.Dev, src.Meta.Inode}] = src
			}
		}
		jobs := []parseJob{}
		changedSources := map[string]bool{}
		for _, src := range d.Sources {
			present[src.Path] = true
			o, ok := old[src.Path]
			if ok && !o.Stale && o.Meta == src.Meta {
				f, openErr := os.Open(sourceReadPath(src))
				if openErr != nil {
					if err = seedSource(src.Path); err != nil {
						return err
					}
					changedSources[src.Path] = true
					o.Stale = true
					o.IngestionReadError = true
					old[src.Path] = o
					if _, err = tx.ExecContext(ctx, "UPDATE sources SET state=? WHERE path=?", encode(o), src.Path); err != nil {
						return err
					}
					d.Warnings = append(d.Warnings, Diagnostic{Code: "unreadable-source", Path: src.Path})
					continue
				} else {
					f.Close()
				}
			}
			if !ok || full || o.Stale || o.Agent != src.Agent || o.Meta != src.Meta || (limits.MaxLines > 0 && src.Agent == "pi" && o.EvidenceVersion < 1) || (limits.MaxLines > 0 && o.Cursor < o.Meta.Size && !o.IncompleteTail) {
				var p *source
				if ok {
					copy := o
					p = &copy
				} else if alias, found := physicalOld[[2]int64{src.Meta.Dev, src.Meta.Inode}]; found {
					copy := alias
					p = &copy
				}
				jobs = append(jobs, parseJob{Source: src, Old: p, Full: full || (p != nil && p.Path != src.Path), Limits: limits})
			} else {
				src.Cursor = o.Cursor
				src.Checkpoint = o.Checkpoint
				src.Header = o.Header
				src.EvidenceVersion = o.EvidenceVersion
				src.IncompleteTail = o.IncompleteTail
				src.Discarding = o.Discarding
				src.DiscardOffset = o.DiscardOffset
				if o.Stale || src.Workspace != o.Workspace || src.Agent != o.Agent || encode(src.Aliases) != encode(o.Aliases) {
					changedSources[src.Path] = true
					if err = seedSource(src.Path); err != nil {
						return err
					}
					if _, err = tx.ExecContext(ctx, "UPDATE sources SET state=? WHERE path=?", encode(src), src.Path); err != nil {
						return err
					}
					old[src.Path] = src
				}
			}
		}
		for p, o := range old {
			if !present[p] && !o.Stale && (within(p, d.UnsafePaths) || (!incompleteDiscovery(d) && activeSource(p, d))) {
				o.Stale = true
				old[p] = o
				changedSources[p] = true
				if err = seedSource(p); err != nil {
					return err
				}
				if _, err = tx.ExecContext(ctx, "UPDATE sources SET state=? WHERE path=?", encode(o), p); err != nil {
					return err
				}
			}
		}
		begin = time.Now()
		if limits.MaxLines > 0 && len(jobs) > 0 {
			if stats.ClaudeMetadataScan != nil && stats.ClaudeMetadataScan.FilesOpened > 0 {
				jobs = nil
			} else {
				jobs, err = fairJob(ctx, tx, "transcript_schedule", jobs)
				if err != nil {
					return err
				}
			}
		}
		finishParse := tracePhase(limits, "parse")
		results := make([]parseResult, len(jobs))
		queue := make(chan int)
		var wg sync.WaitGroup
		for w := 0; w < min(e.workers, len(jobs)); w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := range queue {
					job := jobs[i]
					cursor := int64(0)
					if job.Old != nil {
						cursor = job.Old.Cursor
					}
					begin := time.Now()
					trace(limits, TraceEvent{Event: "source.started", Phase: "parse", Path: sourceReadPath(job.Source), Cursor: cursor, Size: job.Source.Meta.Size})
					results[i] = parseSource(ctx, job)
					trace(limits, TraceEvent{Event: "source.finished", Phase: "parse", Path: sourceReadPath(job.Source), Cursor: results[i].Source.Cursor, Size: job.Source.Meta.Size, DurationMS: time.Since(begin).Milliseconds(), Err: results[i].Err})
				}
			}()
		}
		for i := range jobs {
			select {
			case queue <- i:
			case <-ctx.Done():
				close(queue)
				wg.Wait()
				return ctx.Err()
			}
		}
		close(queue)
		wg.Wait()
		finishParse()
		finishSelection := tracePhase(limits, "selection-accounting")
		defer finishSelection()
		stats.PhaseDurations["parse"] = float64(time.Since(begin).Microseconds()) / 1000
		for i, r := range results {
			mergeStats(&stats, r.Stats)
			s := r.Source
			job := jobs[i]
			if r.Err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				d.Warnings = append(d.Warnings, Diagnostic{Code: r.Err.Error(), Path: s.Path})
				if job.Old != nil {
					o := *job.Old
					if r.Err.Error() == "unreadable-source" {
						o.IngestionReadError = true
					}
					if !o.Stale {
						if err = seedSource(o.Path); err != nil {
							return err
						}
						changedSources[o.Path] = true
					}
					o.Stale = true
					old[o.Path] = o
					if _, err = tx.ExecContext(ctx, "UPDATE sources SET state=? WHERE path=?", encode(o), o.Path); err != nil {
						return err
					}
				} else {
					s.Stale = true
					if r.Err.Error() == "unreadable-source" {
						s.IngestionReadError = true
					}
					old[s.Path] = s
					if _, err = tx.ExecContext(ctx, "INSERT INTO sources(path,state) VALUES(?,?) ON CONFLICT(path) DO UPDATE SET state=excluded.state", s.Path, encode(s)); err != nil {
						return err
					}
				}
				continue
			}
			s.IngestionReadError = false
			job.Source.IngestionReadError = false
			if limits.MaxLines > 0 && r.Reset && job.Old != nil && job.Old.Path == s.Path {
				// A source may change between discovery and parsing. Never let that
				// race fall back to the legacy destructive reset.
				j := replacementJob{Source: job.Source, Old: *job.Old, Phase: "prepare", CursorOffset: -1}
				if _, err = tx.ExecContext(ctx, "INSERT INTO replacement_job VALUES(1,?)", encode(j)); err != nil {
					return err
				}
				return e.replacementStep(ctx, tx, &j, d, old, limits, &stats)
			}
			stats.committedBytes += r.Stats.committedBytes
			if job.Old != nil && job.Old.Path != s.Path {
				alias := job.Old.Path
				if err = seedSource(alias); err != nil {
					return err
				}
				if _, err = tx.ExecContext(ctx, "DELETE FROM sources WHERE path=?", alias); err != nil {
					return err
				}
				if _, err = tx.ExecContext(ctx, "DELETE FROM diagnostics WHERE path=?", alias); err != nil {
					return err
				}
				delete(old, alias)
				changedSources[alias] = true
			}
			if r.Reset {
				// Removing the only explicit cwd can change inheritance in another
				// file of the same session (including Claude subagent files).
				rows, queryErr := tx.QueryContext(ctx, "SELECT DISTINCT agent,session FROM observations WHERE path=? AND cwd<>'' AND session<>''", s.Path)
				if queryErr != nil {
					return queryErr
				}
				type sessionKey struct{ agent, session string }
				removed := []sessionKey{}
				for rows.Next() {
					var k sessionKey
					if err = rows.Scan(&k.agent, &k.session); err != nil {
						rows.Close()
						return err
					}
					removed = append(removed, k)
				}
				err = rows.Err()
				rows.Close()
				if err != nil {
					return err
				}
				for _, k := range removed {
					rows, err = tx.QueryContext(ctx, "SELECT DISTINCT primary_key,fingerprint FROM observations WHERE agent=? AND session=?", k.agent, k.session)
					if err != nil {
						return err
					}
					for rows.Next() {
						var key, fp string
						if err = rows.Scan(&key, &fp); err != nil {
							rows.Close()
							return err
						}
						keys[key] = true
						if fp != "" {
							fps[fp] = true
						}
					}
					err = rows.Err()
					rows.Close()
					if err != nil {
						return err
					}
				}
				if err = seedSource(s.Path); err != nil {
					return err
				}
				if _, err = tx.ExecContext(ctx, "DELETE FROM observations WHERE path=?", s.Path); err != nil {
					return err
				}
				if _, err = tx.ExecContext(ctx, "DELETE FROM diagnostics WHERE path=?", s.Path); err != nil {
					return err
				}
			}
			headerChanged := job.Old == nil || encode(job.Old.Header) != encode(s.Header) || job.Old.Stale || job.Old.Workspace != s.Workspace || job.Old.Agent != s.Agent || encode(job.Old.Aliases) != encode(s.Aliases)
			if headerChanged {
				changedSources[s.Path] = true
				if err = seedSource(s.Path); err != nil {
					return err
				}
			}
			if _, err = tx.ExecContext(ctx, "INSERT INTO sources(path,state) VALUES(?,?) ON CONFLICT(path) DO UPDATE SET state=excluded.state", s.Path, encode(s)); err != nil {
				return err
			}
			old[s.Path] = s
			if _, err = tx.ExecContext(ctx, "DELETE FROM diagnostics WHERE path=? AND code='incomplete-tail'", s.Path); err != nil {
				return err
			}
			for _, o := range r.Observations {
				keys[o.Key] = true
				if o.FP != "" {
					fps[o.FP] = true
				}
				ev := o.Event
				// A newly introduced cwd can change inherited attribution for this session.
				if str(ev.Cwd) != "" && str(ev.SessionID) != "" {
					var n int
					err = tx.QueryRowContext(ctx, "SELECT 1 FROM observations o JOIN sources s ON s.path=o.path WHERE o.agent=? AND o.session=? AND o.cwd=? AND json_extract(s.state,'$.Workspace')=? LIMIT 1", ev.Agent, str(ev.SessionID), str(ev.Cwd), s.Workspace).Scan(&n)
					if err != nil && err.Error() != "sql: no rows in result set" {
						return err
					}
					if n == 0 {
						if limits.MaxLines > 0 {
							if err = deferReplacementSession(ctx, tx, ev.Agent, str(ev.SessionID), old); err != nil {
								return err
							}
						} else {
							rows, err := tx.QueryContext(ctx, "SELECT DISTINCT primary_key,fingerprint FROM observations WHERE agent=? AND session=?", ev.Agent, str(ev.SessionID))
							if err != nil {
								return err
							}
							for rows.Next() {
								var k, f string
								if err = rows.Scan(&k, &f); err != nil {
									rows.Close()
									return err
								}
								keys[k] = true
								if f != "" {
									fps[f] = true
								}
							}
							err = rows.Err()
							rows.Close()
							if err != nil {
								return err
							}
						}
					}
				}
				if _, err = tx.ExecContext(ctx, "INSERT OR REPLACE INTO observations(path,offset,primary_key,fingerprint,session,agent,cwd,fact) VALUES(?,?,?,?,?,?,?,?)", o.Path, o.Offset, o.Key, o.FP, str(ev.SessionID), ev.Agent, str(ev.Cwd), encode(ev)); err != nil {
					return err
				}
				if err = indexClaudeObservation(ctx, tx, o.Path, o.Offset, ev); err != nil {
					return err
				}
			}
			for _, w := range r.Diagnostics {
				if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO diagnostics VALUES(?,?,?)", w.Path, w.Offset, w.Code); err != nil {
					return err
				}
			}
		}
		// Source headers/ancestry are small metadata, never the observation corpus.
		for _, graph := range []map[string]source{baseline, old} {
			sessions := sessionPaths(graph)
			for path := range graph {
				seen := map[string]bool{}
				for p := path; !seen[p]; {
					seen[p] = true
					if changedSources[p] || reselectAll {
						if err = seedSource(path); err != nil {
							return err
						}
						break
					}
					src, ok := graph[p]
					if !ok {
						break
					}
					parent := str(meta(src.Header["parentSession"]))
					if parent == "" {
						break
					}
					next := sessions[parent]
					if next == "" {
						next = canonical(parent)
					}
					p = next
				}
			}
		}
		// A removed cwd during rewrite can change inheritance across files sharing a session.
		for _, r := range results {
			if !r.Reset || r.Err != nil {
				continue
			}
			if jobOld := baseline[r.Source.Path]; str(meta(jobOld.Header["id"])) != "" {
				session := str(meta(jobOld.Header["id"]))
				for p, s := range old {
					if str(meta(s.Header["id"])) == session {
						if err = seedSource(p); err != nil {
							return err
						}
					}
				}
			}
		}
		begin = time.Now()
		deferred := false
		if limits.MaxLines > 0 {
			deferred, err = pendingReplacementPaths(ctx, tx)
			if err != nil {
				return err
			}
			if !deferred {
				var fits bool
				fits, err = boundedReselectFits(ctx, tx, keys, fps, limits)
				if err != nil {
					return err
				}
				deferred = !fits
			}
			if deferred {
				if err = deferNewParsedPaths(ctx, tx, results, baseline); err != nil {
					return err
				}
				seeded := make([]string, 0, len(seededPaths))
				for p := range seededPaths {
					seeded = append(seeded, p)
				}
				sort.Strings(seeded)
				for _, p := range seeded {
					if src, ok := old[p]; ok {
						if err = deferReplacementPath(ctx, tx, src); err != nil {
							return err
						}
					} else if src, ok := baseline[p]; ok {
						if err = deferReplacementPath(ctx, tx, src); err != nil {
							return err
						}
					}
				}
			}
		}
		if !deferred {
			if err = e.reselect(ctx, tx, old, d, keys, fps, &stats); err != nil {
				return err
			}
		}
		if err = reconcileClaudeMetadata(ctx, tx, &stats); err != nil {
			return err
		}
		if err = finishClaudeMetadataCoverage(ctx, tx, &d, &stats); err != nil {
			return err
		}
		stats.PhaseDurations["selection_accounting"] = float64(time.Since(begin).Microseconds()) / 1000
		diagnosticQuery := "SELECT path,offset,code,0 FROM diagnostics ORDER BY path,offset,code"
		if stats.bounded {
			diagnosticQuery = "SELECT path,0,code,count(*) FROM diagnostics GROUP BY path,code ORDER BY path,code"
		}
		rows, err := tx.QueryContext(ctx, diagnosticQuery)
		if err != nil {
			return err
		}
		for rows.Next() {
			var w Diagnostic
			if err = rows.Scan(&w.Path, &w.Offset, &w.Code, &w.Count); err != nil {
				rows.Close()
				return err
			}
			d.Warnings = append(d.Warnings, w)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		for p, s := range old {
			if s.Stale && (limits.MaxLines == 0 || activeSource(p, d)) {
				d.Warnings = append(d.Warnings, Diagnostic{Code: "stale-source", Path: p})
			}
		}
		sort.Slice(d.Warnings, func(i, j int) bool {
			a, b := d.Warnings[i], d.Warnings[j]
			if a.Path != b.Path {
				return a.Path < b.Path
			}
			if a.Offset != b.Offset {
				return a.Offset < b.Offset
			}
			return a.Code < b.Code
		})
		stats.Warnings = d.Warnings
		if err = setting(ctx, tx, "coverage", d.Warnings); err != nil {
			return err
		}
		if err = setting(ctx, tx, "attribution", struct {
			Repositories []string
			PathMaps     map[string]string
		}{d.Repositories, cfg.PathMaps}); err != nil {
			return err
		}
		if err := setting(ctx, tx, "selection_version", selectionVersion); err != nil {
			return err
		}
		if limits.MaxLines > 0 {
			var state UpdateState
			var saved string
			if err := tx.QueryRowContext(ctx, "SELECT value FROM settings WHERE key='update_state'").Scan(&saved); err == nil {
				if err := decode(saved, &state); err != nil {
					return err
				}
			}
			now := time.Now().UTC()
			if state.StartedAt == nil {
				state.StartedAt = &now
			}
			state.UpdatedAt = &now
			state.BytesCommitted += stats.committedBytes
			state.Diagnostics = scopedDiagnostics(d)
			state.FilesCompleted = 0
			state.FilesPending = 0
			for _, src := range d.Sources {
				prior, ok := old[src.Path]
				if ok && sourceComplete(prior, src) {
					state.FilesCompleted++
				} else {
					state.FilesPending++
				}
			}
			metaRows, queryErr := tx.QueryContext(ctx, "SELECT state FROM claude_metadata_sources")
			if queryErr != nil {
				return queryErr
			}
			metadataState := map[string]source{}
			for metaRows.Next() {
				var raw string
				var src source
				if err = metaRows.Scan(&raw); err != nil {
					metaRows.Close()
					return err
				}
				if err = decode(raw, &src); err != nil {
					metaRows.Close()
					return err
				}
				metadataState[src.Path] = src
			}
			if err = metaRows.Err(); err != nil {
				metaRows.Close()
				return err
			}
			metaRows.Close()
			for _, src := range d.MetadataSources {
				prior, ok := metadataState[src.Path]
				if ok && sourceComplete(prior, src) {
					state.FilesCompleted++
				} else {
					state.FilesPending++
				}
			}
			for path, prior := range old {
				if !present[path] && activeSource(path, d) {
					state.FilesPending++
					if !prior.Stale && incompleteDiscovery(d) {
						state.Diagnostics = append(state.Diagnostics, Diagnostic{Code: "discovery-incomplete"})
					}
				}
			}
			failed := false
			for _, diag := range state.Diagnostics {
				if failureCode(diag.Code) {
					failed = true
				}
			}
			pending, pendingErr := pendingReplacementPaths(ctx, tx)
			if pendingErr != nil {
				return pendingErr
			}
			_, suspendedJob, jobErr := loadReplacement(ctx, tx)
			if jobErr != nil {
				return jobErr
			}
			pending = pending || suspendedJob
			state.Complete = state.FilesPending == 0 && !failed && !pending
			if pending && state.FilesPending == 0 {
				state.FilesPending = 1
			}
			state.Phase = "initializing"
			if state.LastSuccessAt != nil {
				state.Phase = "updating"
			}
			if state.Complete {
				state.Phase = "ready"
				state.LastSuccessAt = &now
			}
			if failed {
				state.Phase = "failed"
			}
			return setting(ctx, tx, "update_state", state)
		}
		return nil
	})
	stats.PhaseDurations["total"] = float64(time.Since(started).Microseconds()) / 1000
	return stats, err
}
