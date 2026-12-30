package spend

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"sort"
	"sync"
	"time"
)

type metadataParseResult struct {
	Source         source
	CommittedBytes int64
	Reset          bool
	Records        []MetadataReference
	Independent    []struct {
		Offset      int64
		Observation operationObservation
	}
	Diagnostics []Diagnostic
	Stats       ClaudeMetadataScan
	Err         error
}

func parseMetadataSource(ctx context.Context, j parseJob) (r metadataParseResult) {
	r = metadataParseResult{Source: j.Source, Stats: ClaudeMetadataScan{FilesOpened: 1}}
	s := &r.Source
	f, err := os.Open(sourceReadPath(*s))
	if err != nil {
		r.Err = fmt.Errorf("claude-metadata-unreadable-source")
		return r
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || metadataOf(st) != s.Meta || canonical(sourceReadPath(*s)) != sourceReadPath(*s) {
		r.Err = fmt.Errorf("claude-metadata-source-changed")
		return r
	}
	reset := j.Full || j.Old == nil
	cpStats := ScanStats{}
	defer func() { r.Stats.CheckpointBytes = cpStats.CheckpointBytes }()
	if o := j.Old; o != nil {
		reset = reset || s.Meta.Dev != o.Meta.Dev || s.Meta.Inode != o.Meta.Inode || s.Meta.Size < o.Meta.Size || (s.Meta.Size <= o.Meta.Size && s.Meta != o.Meta)
		if !reset {
			cp, err := checkpoint(f, o.Cursor, &cpStats)
			r.Stats.FilesHashed = 1
			if err != nil {
				r.Err = fmt.Errorf("claude-metadata-unreadable-source")
				return r
			}
			reset = cp != o.Checkpoint
		}
		if !reset {
			s.Cursor = o.Cursor
			s.Discarding, s.DiscardOffset = o.Discarding, o.DiscardOffset
		}
	}
	r.Reset = reset
	if reset {
		s.Cursor = 0
	}
	if _, err = f.Seek(s.Cursor, 0); err != nil {
		r.Err = fmt.Errorf("claude-metadata-unreadable-source")
		return r
	}
	start := s.Cursor
	maxBytes, maxLines, maxFrame := parseLimits(j)
	reader := bufio.NewReaderSize(io.LimitReader(f, min(s.Meta.Size-s.Cursor, maxBytes)), 32*1024)
	for {
		if err = ctx.Err(); err != nil {
			r.Err = err
			return r
		}
		if r.Stats.LinesRead >= maxLines || r.Stats.BytesRead >= maxBytes {
			break
		}
		offset := s.Cursor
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
						r.Diagnostics = append(r.Diagnostics, Diagnostic{Code: "claude-metadata-invalid-record", Path: s.Path, Offset: offset})
					}
					s.Discarding = true
					s.Cursor += length
				}
			} else if s.Discarding {
				s.Cursor += length
				s.IncompleteTail = true
				r.Diagnostics = append(r.Diagnostics, Diagnostic{Code: "claude-metadata-incomplete-tail", Path: s.Path, Offset: s.DiscardOffset})
			} else {
				s.IncompleteTail = true
				r.Diagnostics = append(r.Diagnostics, Diagnostic{Code: "claude-metadata-incomplete-tail", Path: s.Path, Offset: offset})
			}
			break
		}
		s.Cursor += length
		r.Stats.LinesRead++
		if oversized || s.Discarding {
			if s.Discarding {
				offset = s.DiscardOffset
			}
			s.Discarding = false
			r.Diagnostics = append(r.Diagnostics, Diagnostic{Code: "claude-metadata-invalid-record", Path: s.Path, Offset: offset})
			continue
		}
		r.Stats.RecordsDecoded++
		if s.Agent == "cloud-usage-v2" {
			o, code := parseV2(line[:len(line)-1])
			if code != "" {
				r.Diagnostics = append(r.Diagnostics, Diagnostic{Code: code, Path: s.Path, Offset: offset})
			} else {
				r.Independent = append(r.Independent, struct {
					Offset      int64
					Observation operationObservation
				}{offset, o})
			}
			continue
		}
		record, code := parseClaudeMetadata(line[:len(line)-1])
		if code == "" && ((s.Agent == "cloud-usage-metadata" && record.Producer != "claude-code") ||
			(s.Agent == "claude-metadata" && record.Producer != "")) {
			code = "claude-metadata-invalid-record"
		}
		if code != "" {
			r.Diagnostics = append(r.Diagnostics, Diagnostic{Code: code, Path: s.Path, Offset: offset})
			continue
		}
		r.Records = append(r.Records, MetadataReference{ClaudeMetadataRecord: record, Path: s.Path, Offset: offset})
	}
	s.Checkpoint, err = checkpoint(f, s.Cursor, &cpStats)
	r.Stats.FilesHashed = 1
	r.Stats.CheckpointBytes = cpStats.CheckpointBytes
	if err != nil {
		r.Err = fmt.Errorf("claude-metadata-unreadable-source")
		return r
	}
	after, err := f.Stat()
	pathAfter, pathErr := os.Stat(sourceReadPath(*s))
	if err != nil || pathErr != nil || metadataOf(after) != s.Meta || metadataOf(pathAfter) != s.Meta || canonical(sourceReadPath(*s)) != sourceReadPath(*s) {
		r.Err = fmt.Errorf("claude-metadata-source-changed")
	} else {
		r.CommittedBytes = s.Cursor - start
	}
	return r
}
func seedMetadataSource(ctx context.Context, tx sqlRunner, path string, pairs map[joinKey]bool) error {
	rows, err := tx.QueryContext(ctx, `SELECT session_id,request_id FROM claude_metadata_records WHERE path=? UNION SELECT b.session_id,b.request_id FROM claude_metadata_records a JOIN claude_metadata_records b ON a.writer_id=b.writer_id AND a.sequence=b.sequence WHERE a.path=?`, path, path)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var s, r *string
		if err = rows.Scan(&s, &r); err != nil {
			return err
		}
		k := joinKey{str(s), str(r)}
		if k.complete() {
			pairs[k] = true
		}
	}
	return rows.Err()
}
func needsTranscriptParse(src source, o source, ok bool, full bool, limits AdvanceOptions) bool {
	return !ok || full || o.Stale || o.Agent != src.Agent || o.Meta != src.Meta ||
		(limits.MaxLines > 0 && src.Agent == "pi" && o.EvidenceVersion < 1) ||
		(limits.MaxLines > 0 && o.Cursor < o.Meta.Size && !o.IncompleteTail)
}

func hasPendingTranscriptWork(ctx context.Context, tx sqlRunner, d *discovery, full bool, limits AdvanceOptions) (bool, error) {
	if len(d.Sources) == 0 {
		return false, nil
	}
	old, err := loadSources(ctx, tx)
	if err != nil {
		return false, err
	}
	for _, src := range d.Sources {
		o, ok := old[src.Path]
		if needsTranscriptParse(src, o, ok, full, limits) {
			return true, nil
		}
	}
	return false, nil
}

func (e *Engine) updateClaudeMetadata(ctx context.Context, tx sqlRunner, d *discovery, full bool, stats *ScanStats, limits AdvanceOptions) error {
	summary, summaryErr := metadataSummary(ctx, tx)
	if summaryErr != nil {
		return summaryErr
	}
	old := map[string]source{}
	rows, err := tx.QueryContext(ctx, "SELECT path,state FROM claude_metadata_sources")
	if err != nil {
		return err
	}
	for rows.Next() {
		var p, raw string
		if err = rows.Scan(&p, &raw); err != nil {
			rows.Close()
			return err
		}
		var s source
		if err = decode(raw, &s); err != nil {
			rows.Close()
			return err
		}
		old[p] = s
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	// Discovery-only directory warnings describe current membership, not retained
	// journal facts. Clear them even when the last problematic directory vanished.
	// Indexed journal parsing/stale diagnostics remain auditable until restoration.
	if _, err = tx.ExecContext(ctx, "DELETE FROM claude_metadata_diagnostics WHERE code IN ('claude-metadata-unsupported-version','claude-metadata-unreadable-source') AND offset=0 AND path NOT IN (SELECT path FROM claude_metadata_sources)"); err != nil {
		return err
	}
	if len(old)+len(d.MetadataSources)+len(d.MetadataWarnings) == 0 {
		return nil
	}
	if stats.ClaudeMetadataScan == nil {
		stats.ClaudeMetadataScan = &ClaudeMetadataScan{}
	}
	present := map[string]bool{}
	jobs := []parseJob{}
	changed := map[string]bool{}
	verified := map[string]source{}
	stale := func(o source, code string) error {
		if !o.Stale {
			if err := seedMetadataSource(ctx, tx, o.Path, stats.metadataPairs); err != nil {
				return err
			}
			changed[o.Path] = true
		}
		o.Stale = true
		old[o.Path] = o
		if _, err := tx.ExecContext(ctx, "UPDATE claude_metadata_sources SET state=? WHERE path=?", encode(o), o.Path); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO claude_metadata_diagnostics(path,offset,code) VALUES(?,0,?)", o.Path, code)
		return err
	}
	for _, s := range d.MetadataSources {
		present[s.Path] = true
		o, ok := old[s.Path]
		if ok && !o.Stale && o.Meta == s.Meta {
			f, openErr := os.Open(sourceReadPath(s))
			if openErr != nil {
				d.MetadataWarnings = append(d.MetadataWarnings, Diagnostic{Code: "claude-metadata-unreadable-source", Path: s.Path})
				if err = stale(o, "claude-metadata-unreadable-source"); err != nil {
					return err
				}
				continue
			} else {
				f.Close()
			}
		}
		if !ok || full || o.Stale || o.Meta != s.Meta || (limits.MaxLines > 0 && o.Cursor < o.Meta.Size && !o.IncompleteTail) {
			var prior *source
			if ok {
				prior = &o
			}
			jobs = append(jobs, parseJob{Source: s, Old: prior, Full: full, Limits: limits})
		} else if sourceReadPath(s) != sourceReadPath(o) || s.Workspace != o.Workspace || encode(s.Aliases) != encode(o.Aliases) {
			verified[s.Path] = s
			// Fresh discovery/open verification supplies read identity, not the
			// retained logical key. Preserve completed cursor/checkpoint and rows.
			o.ReadPath = s.ReadPath
			o.Workspace = s.Workspace
			o.Aliases = s.Aliases
			if _, err = tx.ExecContext(ctx, "UPDATE claude_metadata_sources SET state=? WHERE path=?", encode(o), s.Path); err != nil {
				return err
			}
		} else {
			verified[s.Path] = s
		}
	}
	for p, o := range old {
		if !present[p] && (within(p, d.UnsafePaths) || (!incompleteDiscovery(*d) && activeSource(p, *d))) {
			if err = stale(o, "claude-metadata-stale-source"); err != nil {
				return err
			}
		}
	}
	if limits.MaxLines > 0 && len(jobs) > 0 {
		var class string
		_ = tx.QueryRowContext(ctx, "SELECT value FROM settings WHERE key='batch_class'").Scan(&class)
		yieldToTranscript := false
		if class == "metadata" && len(d.Sources) > 0 {
			yieldToTranscript, err = hasPendingTranscriptWork(ctx, tx, d, full, limits)
			if err != nil {
				return err
			}
		}
		if yieldToTranscript {
			jobs = nil
			_, err = tx.ExecContext(ctx, "INSERT INTO settings(key,value) VALUES('batch_class','transcript') ON CONFLICT(key) DO UPDATE SET value=excluded.value")
		} else {
			jobs, err = fairJob(ctx, tx, "metadata_schedule", jobs)
			if err == nil {
				_, err = tx.ExecContext(ctx, "INSERT INTO settings(key,value) VALUES('batch_class','metadata') ON CONFLICT(key) DO UPDATE SET value=excluded.value")
			}
		}
		if err != nil {
			return err
		}
	}
	results := make([]metadataParseResult, len(jobs))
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
				trace(limits, TraceEvent{Event: "source.started", Phase: "metadata", Path: sourceReadPath(job.Source), Cursor: cursor, Size: job.Source.Meta.Size})
				results[i] = parseMetadataSource(ctx, job)
				trace(limits, TraceEvent{Event: "source.finished", Phase: "metadata", Path: sourceReadPath(job.Source), Cursor: results[i].Source.Cursor, Size: job.Source.Meta.Size, DurationMS: time.Since(begin).Milliseconds(), Err: results[i].Err})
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
	for i, r := range results {
		m := stats.ClaudeMetadataScan
		m.FilesOpened += r.Stats.FilesOpened
		m.FilesHashed += r.Stats.FilesHashed
		m.CheckpointBytes += r.Stats.CheckpointBytes
		m.BytesRead += r.Stats.BytesRead
		m.LinesRead += r.Stats.LinesRead
		m.RecordsDecoded += r.Stats.RecordsDecoded
		s := r.Source
		if r.Err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			d.MetadataWarnings = append(d.MetadataWarnings, Diagnostic{Code: r.Err.Error(), Path: s.Path})
			if jobs[i].Old != nil {
				if err = stale(*jobs[i].Old, r.Err.Error()); err != nil {
					return err
				}
			} else {
				s.Stale = true
				old[s.Path] = s
				if _, err = tx.ExecContext(ctx, "INSERT INTO claude_metadata_sources(path,state) VALUES(?,?) ON CONFLICT(path) DO UPDATE SET state=excluded.state", s.Path, encode(s)); err != nil {
					return err
				}
				if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO claude_metadata_diagnostics(path,offset,code) VALUES(?,0,?)", s.Path, r.Err.Error()); err != nil {
					return err
				}
			}
			continue
		}
		stats.committedBytes += r.CommittedBytes
		verified[s.Path] = s
		if r.Reset || (jobs[i].Old != nil && jobs[i].Old.Stale) {
			if err = seedMetadataSource(ctx, tx, s.Path, stats.metadataPairs); err != nil {
				return err
			}
			changed[s.Path] = true
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO claude_metadata_sources(path,state) VALUES(?,?) ON CONFLICT(path) DO UPDATE SET state=excluded.state", s.Path, encode(s)); err != nil {
			return err
		}
		old[s.Path] = s
		if r.Reset {
			if _, err = tx.ExecContext(ctx, "DELETE FROM independent_observations WHERE path=?", s.Path); err != nil {
				return err
			}
			var removed, joinable int64
			if err = tx.QueryRowContext(ctx, "SELECT count(*),coalesce(sum(session_id IS NOT NULL AND request_id IS NOT NULL),0) FROM claude_metadata_records WHERE path=?", s.Path).Scan(&removed, &joinable); err != nil {
				return err
			}
			summary.Records -= removed
			summary.JoinableRecords -= joinable
			summary.UnjoinableRecords -= removed - joinable
			if _, err = tx.ExecContext(ctx, "DELETE FROM claude_metadata_records WHERE path=?", s.Path); err != nil {
				return err
			}
			if _, err = tx.ExecContext(ctx, "DELETE FROM claude_metadata_diagnostics WHERE path=?", s.Path); err != nil {
				return err
			}
		}
		if _, err = tx.ExecContext(ctx, "DELETE FROM claude_metadata_diagnostics WHERE path=? AND code IN ('claude-metadata-incomplete-tail','claude-metadata-stale-source','claude-metadata-source-changed','claude-metadata-unreadable-source')", s.Path); err != nil {
			return err
		}
		for _, ind := range r.Independent {
			if err = storeIndependent(ctx, tx, s.Path, sourceReadPath(s), ind.Offset, ind.Observation, s.Workspace, s.Aliases...); err != nil {
				return err
			}
		}
		for _, ref := range r.Records {
			rec := ref.ClaudeMetadataRecord
			if k := recordKey(rec); k.complete() {
				stats.metadataPairs[k] = true
			}
			partners, queryErr := tx.QueryContext(ctx, "SELECT session_id,request_id FROM claude_metadata_records WHERE writer_id=? AND sequence=?", rec.WriterID, rec.Sequence)
			if queryErr != nil {
				return queryErr
			}
			for partners.Next() {
				var a, b *string
				if err = partners.Scan(&a, &b); err != nil {
					partners.Close()
					return err
				}
				k := joinKey{str(a), str(b)}
				if k.complete() {
					stats.metadataPairs[k] = true
				}
			}
			err = partners.Err()
			partners.Close()
			if err != nil {
				return err
			}
			summary.Records++
			if recordKey(rec).complete() {
				summary.JoinableRecords++
			} else {
				summary.UnjoinableRecords++
				r.Diagnostics = append(r.Diagnostics, Diagnostic{Code: "claude-metadata-unjoinable", Path: s.Path, Offset: ref.Offset})
			}
			if _, err = tx.ExecContext(ctx, "INSERT INTO claude_metadata_records(path,offset,writer_id,sequence,session_id,request_id,fact) VALUES(?,?,?,?,?,?,?)", s.Path, ref.Offset, rec.WriterID, rec.Sequence, rec.SessionID, rec.RequestID, encode(rec)); err != nil {
				return err
			}
		}
		for _, diag := range r.Diagnostics {
			if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO claude_metadata_diagnostics(path,offset,code) VALUES(?,?,?)", diag.Path, diag.Offset, diag.Code); err != nil {
				return err
			}
		}
	}
	for p := range changed {
		if err = seedMetadataSource(ctx, tx, p, stats.metadataPairs); err != nil {
			return err
		}
	}
	// Aliases are physical evidence, not additional rows. A renamed hardlink's old
	// retained copy must not remain stale when the same physical file is active.
	for p, o := range old {
		if present[p] || !o.Stale {
			continue
		}
		for _, s := range verified {
			if s.Meta.Dev == o.Meta.Dev && s.Meta.Inode == o.Meta.Inode {
				if err = seedMetadataSource(ctx, tx, p, stats.metadataPairs); err != nil {
					return err
				}
				var removed, joinable int64
				if err = tx.QueryRowContext(ctx, "SELECT count(*),coalesce(sum(session_id IS NOT NULL AND request_id IS NOT NULL),0) FROM claude_metadata_records WHERE path=?", p).Scan(&removed, &joinable); err != nil {
					return err
				}
				summary.Records -= removed
				summary.JoinableRecords -= joinable
				summary.UnjoinableRecords -= removed - joinable
				if _, err = tx.ExecContext(ctx, "DELETE FROM claude_metadata_sources WHERE path=?", p); err != nil {
					return err
				}
				if _, err = tx.ExecContext(ctx, "DELETE FROM claude_metadata_diagnostics WHERE path=?", p); err != nil {
					return err
				}
				break
			}
		}
	}
	// Reinsert this discovery's directory warnings and current parse failures.
	for _, w := range d.MetadataWarnings {
		if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO claude_metadata_diagnostics(path,offset,code) VALUES(?,?,?)", w.Path, w.Offset, w.Code); err != nil {
			return err
		}
	}
	return setting(ctx, tx, "claude_metadata_summary", summary)
}
func sortedPairs(m map[joinKey]bool) []joinKey {
	out := []joinKey{}
	for k := range m {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Session != out[j].Session {
			return out[i].Session < out[j].Session
		}
		return out[i].Request < out[j].Request
	})
	return out
}
