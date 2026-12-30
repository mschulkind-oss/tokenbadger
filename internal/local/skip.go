package local

// Incremental skip: reuse stored per-file partials for unchanged files.
//
// A stored partial is the FilePartial of one session file (candidate
// observations with pre-merge keys, per-file counters, diagnostics),
// persisted in a sidecar file next to the v8 NDJSON line cache. On a later
// Scan, a file whose current stat fingerprint matches the stored stamp is
// skipped entirely — neither the source file nor its line-cache entry is
// read — and the stored candidates rejoin the deterministic sorted-path
// add() replay via mergeFilePartials.
//
// Sidecar, not a v8 extension, deliberately: the v8 line cache is consumed
// incrementally line by line, while a partial is one JSON document of
// complete observations. Embedding partials in the NDJSON framing would
// couple two lifecycles and force every cache hit to read the lines file
// anyway; a sidecar lets a hit bypass both reads and leaves v8 readers
// (which never look at the sidecar) fully compatible. Stale readers fall
// back to a full parse simply by ignoring the unknown file, and this
// reader falls back on any version/stamp/since mismatch.
//
// Correctness notes:
//   - Stamp validation reuses fingerprint() (dev+ino+size+mtime-ns+ctime),
//     the same stat contract as the line cache; --revalidate bypasses both.
//   - Pending observations are Since-filtered at emit time, so the scan's
//     Since bound is stored and must match for a hit.
//   - Partials from a torn parse (out.partial, the mid-scan rename race)
//     are never stored, and stored Reused/Parsed/CacheBytesRead counters
//     are never refolded: a hit increments Collection.PartialsReused and
//     refolds only the source size, counters and diagnostics.
//   - Conflict closure is the full sorted-path replay (mergeFilePartials),
//     not a key-subset patch: add() state (gen windows, better()
//     tiebreaks, conflict marks, retro-flips) is global and order
//     dependent, so every partial — reused or freshly parsed — replays in
//     sorted path order exactly as a full scan does.

import (
	"os"
	"path/filepath"
	"time"
)

// partialCacheVersion versions the sidecar namespace. A mismatch falls back
// to a full parse (which rewrites the sidecar), so old and new readers
// interoperate by doing extra work, never by serving stale candidates.
// It is coupled to sessionCacheVersion: every sidecar also stores the
// sessionCacheVersion current when it was written, and a hit requires
// equality with the running sessionCacheVersion. Bumping the line-cache
// version therefore invalidates all sidecars mechanically, even when the
// sidecar schema itself is unchanged (see docs/qa/incremental-cache-gates.md).
const partialCacheVersion = 1

// partialLoadCap bounds a sidecar read; storePartial never writes a sidecar
// larger than this, or every later scan would rewrite it after a load miss.
const partialLoadCap = 64 << 20

// storedObservation mirrors Observation's candidate fields. Observation's
// ID and Session carry json:"-" (they are internal matching keys), so a
// plain marshal would silently drop them; this mirror keeps them explicit.
// Merge-assigned fields (IdentityKey, Disposition, Grain, SourceKind, Repo,
// Home, Source) are never stored — add() assigns them at replay from the
// current task's Home/Source.
type storedObservation struct {
	ID                            string             `json:"id"`
	IsUpstreamGenID               bool               `json:"is_upstream_gen_id,omitempty"`
	Session                       string             `json:"session,omitempty"`
	Agent                         string             `json:"agent"`
	Kind                          string             `json:"kind,omitempty"`
	Model                         string             `json:"model"`
	Provider                      string             `json:"provider"`
	Time                          time.Time          `json:"time"`
	Tokens                        Tokens             `json:"tokens"`
	Premium                       *float64           `json:"premium_requests,omitempty"`
	Steps                         *int64             `json:"steps,omitempty"`
	MeteredResponses              *int64             `json:"metered_responses,omitempty"`
	ActualUSD                     *string            `json:"actual_usd,omitempty"`
	ActualUSDSource               string             `json:"actual_usd_source,omitempty"`
	Performance                   *Performance       `json:"performance,omitempty"`
	TokStats                      *TokStats          `json:"tokstats,omitempty"`
	RequestedSettings             *RequestedSettings `json:"requested_settings,omitempty"`
	MessageRequestedThinkingLevel *MessageThinking   `json:"message_requested_thinking_level,omitempty"`
}

type storedWarn struct {
	Code   string `json:"code"`
	Source string `json:"source"`
}

type storedPartial struct {
	Version int `json:"version"`
	// SessionCacheVersion is the sessionCacheVersion at write time; a hit
	// requires it to equal the running sessionCacheVersion.
	SessionCacheVersion int                 `json:"session_cache_version"`
	Stamp               string              `json:"stamp"`
	SinceUnixNano       int64               `json:"since_unix_nano"`
	Pending             []storedObservation `json:"pending"`
	Rejected            int                 `json:"rejected"`
	Warns               []storedWarn        `json:"warns"`
	BytesRead           int64               `json:"source_bytes_read"`
}

func freezeObservation(x Observation) storedObservation {
	return storedObservation{
		ID:                            x.ID,
		IsUpstreamGenID:               x.IsUpstreamGenID,
		Session:                       x.Session,
		Agent:                         x.Agent,
		Kind:                          x.Kind,
		Model:                         x.Model,
		Provider:                      x.Provider,
		Time:                          x.Time,
		Tokens:                        x.Tokens,
		Premium:                       x.Premium,
		Steps:                         x.Steps,
		MeteredResponses:              x.MeteredResponses,
		ActualUSD:                     x.ActualUSD,
		ActualUSDSource:               x.ActualUSDSource,
		Performance:                   x.Performance,
		TokStats:                      x.TokStats,
		RequestedSettings:             x.RequestedSettings,
		MessageRequestedThinkingLevel: x.MessageRequestedThinkingLevel,
	}
}

func thawObservation(s storedObservation) Observation {
	return Observation{
		ID:                            s.ID,
		IsUpstreamGenID:               s.IsUpstreamGenID,
		Session:                       s.Session,
		Agent:                         s.Agent,
		Kind:                          s.Kind,
		Model:                         s.Model,
		Provider:                      s.Provider,
		Time:                          s.Time,
		Tokens:                        s.Tokens,
		Premium:                       s.Premium,
		Steps:                         s.Steps,
		MeteredResponses:              s.MeteredResponses,
		ActualUSD:                     s.ActualUSD,
		ActualUSDSource:               s.ActualUSDSource,
		Performance:                   s.Performance,
		TokStats:                      s.TokStats,
		RequestedSettings:             s.RequestedSettings,
		MessageRequestedThinkingLevel: s.MessageRequestedThinkingLevel,
	}
}

// partialCachePath names the sidecar for an absolute session path. The
// "-partial" suffix keeps it disjoint from the "<hash>.json" v8 line cache
// and the "<hash>-workflow.json" workflow cache.
func partialCachePath(dir, path string) string {
	return filepath.Join(dir, hashKey(path)+"-partial.json")
}

// loadStoredPartial returns the stored candidates for path when the sidecar
// version, stamp and Since bound all match. Anything else — missing file,
// oversized/non-regular entry, bad JSON, version or stamp or Since
// mismatch — is a miss (false), never an error: the caller parses fully.
func loadStoredPartial(dir, path, stamp string, since time.Time) (storedPartial, bool) {
	var s storedPartial
	if dir == "" || stamp == "" {
		return s, false
	}
	cp := partialCachePath(dir, path)
	b, cacheSt, e := readBoundedWithStat(cp, partialLoadCap)
	if e != nil {
		return s, false
	}
	if jsonUnmarshal(b, &s) != nil {
		return s, false
	}
	if s.Version != partialCacheVersion || s.SessionCacheVersion != sessionCacheVersion || s.Stamp != stamp || s.Stamp == "" {
		return s, false
	}
	if s.SinceUnixNano != since.UnixNano() {
		return s, false
	}
	touchCacheIfStale(cp, cacheSt, time.Now())
	return s, true
}

// storePartial persists a freshly parsed partial. Torn parses (Partial, the
// end-of-scan restat mismatch) and stamp-less outcomes (open failures,
// file_bound) are never stored: their candidates may mix old/new content.
func storePartial(dir string, since time.Time, p FilePartial) {
	if dir == "" || p.Stamp == "" || p.Partial {
		return
	}
	// Persist the stamp-time source size, not parse-time p.BytesRead:
	// the latter is 0 when this parse was seeded from a line-cache hit,
	// which would make a later partial hit's BytesRead history-dependent.
	bytesRead := p.BytesRead
	if st, e := os.Stat(p.Path); e == nil && st.Mode().IsRegular() {
		bytesRead = st.Size()
	}
	s := storedPartial{
		Version:             partialCacheVersion,
		SessionCacheVersion: sessionCacheVersion,
		Stamp:               p.Stamp,
		SinceUnixNano:       since.UnixNano(),
		Rejected:            p.Rejected,
		BytesRead:           bytesRead,
	}
	for _, x := range p.Pending {
		s.Pending = append(s.Pending, freezeObservation(x))
	}
	for _, w := range p.Warns {
		s.Warns = append(s.Warns, storedWarn{Code: w.code, Source: w.source})
	}
	b, e := jsonMarshal(s)
	if e != nil || int64(len(b)) > partialLoadCap {
		// Never store a sidecar loadStoredPartial would reject as
		// oversized; that would rewrite it on every scan.
		return
	}
	// temp+rename with mode 0600 via atomicWriteFile: concurrent readers
	// never see a torn sidecar, and private-cache permissions hold.
	atomicWriteFile(partialCachePath(dir, p.Path), b)
}

// partialFromStored rebuilds a merge-ready FilePartial from a sidecar hit.
// Path/Source/Home/Agent always come from the current task (merge assigns
// Repo/Home/Source from them); Units/Min/Max are recomputed from the
// thawed candidates exactly as newFilePartial does. Counters from the
// original parse run are not refolded — the caller counts the hit in
// Collection.PartialsReused instead — except BytesRead, the source size at
// stamp time, which keeps source-bytes accounting stable across runs.
func partialFromStored(t sessionTask, stamp string, s storedPartial) FilePartial {
	p := FilePartial{
		Path:      t.path,
		Stamp:     stamp,
		Source:    t.source,
		Home:      t.home,
		Agent:     t.agent,
		Rejected:  s.Rejected,
		BytesRead: s.BytesRead,
		Read:      true,
	}
	for _, so := range s.Pending {
		p.Pending = append(p.Pending, thawObservation(so))
	}
	for _, w := range s.Warns {
		p.Warns = append(p.Warns, sessionWarn{code: w.Code, source: w.Source})
	}
	p.Units = len(p.Pending)
	for i, x := range p.Pending {
		tm := x.Time
		if tm.IsZero() {
			continue
		}
		if p.MinTime == nil || tm.Before(*p.MinTime) {
			t := p.Pending[i].Time
			p.MinTime = &t
		}
		if p.MaxTime == nil || tm.After(*p.MaxTime) {
			t := p.Pending[i].Time
			p.MaxTime = &t
		}
	}
	return p
}

// scanPartials parses session tasks with skip: files whose live stat
// fingerprint matches a stored sidecar reuse it without reading the file;
// the rest parse via the worker pool and refresh their sidecars. It returns
// the partials for the caller's mergeFilePartials replay plus the hit
// count for Collection.PartialsReused. With Revalidate or no cache dir,
// every file parses and no sidecar is read (revalidate still refreshes
// sidecars, since its parses are the freshest available).
func scanPartials(o Options, tasks []sessionTask) ([]FilePartial, int) {
	load := o.CacheDir != "" && !o.Revalidate
	store := o.CacheDir != ""
	stamps := make([]string, len(tasks))
	var miss []sessionTask
	partials := make([]FilePartial, 0, len(tasks))
	hits := 0
	if load {
		for i, t := range tasks {
			if st, e := os.Stat(t.path); e == nil && st.Mode().IsRegular() {
				stamps[i] = fingerprint(st)
			}
			if stamps[i] == "" {
				miss = append(miss, t)
				continue
			}
			if s, ok := loadStoredPartial(o.CacheDir, t.path, stamps[i], o.Since); ok {
				partials = append(partials, partialFromStored(t, stamps[i], s))
				hits++
				continue
			}
			miss = append(miss, t)
		}
	} else {
		miss = tasks
	}
	outs := runSessionTasks(o, miss)
	for i, t := range miss {
		p := newFilePartial(t, outs[i])
		if store {
			storePartial(o.CacheDir, o.Since, p)
		}
		partials = append(partials, p)
	}
	return partials, hits
}
