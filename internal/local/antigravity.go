// Architecture and invariants: docs/reference/agy-token-accounting.md
package local

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// unknownModel is the model label used when no positive per-session evidence
// (such as a transcript model-selection line) names one. It is a literal,
// never a guess: an unattributed model stays unknown.
const unknownModel = "unknown"

// brainModelSegment is one contiguous run of steps that ran under one model
// label. A session that switches models mid-conversation yields one segment
// per model, each with its own time span and token sums, so a metered step is
// attributed to the model that was active when it ran.
//
// Token sums are nil unless every metered line in the segment carried that
// field, the same nil-vs-zero rule the session-level sums use.
type brainModelSegment struct {
	Model          string
	ReasoningLevel string
	First          time.Time
	Last           time.Time
	Steps          int
	Metered        int
	Input          *int64
	CacheRead      *int64
	Output         *int64
	// inN/cacheN/outN count the metered lines that carried each field, so a
	// segment's sum is reported only when every metered line carried it.
	inN, cacheN, outN int
}

// AntigravitySegment is the exported view of one brainModelSegment: the
// per-model attribution evidence behind the gemini/antigravity session
// observations, and the join input for quota edge attribution.
type AntigravitySegment struct {
	Session        string    `json:"session"`
	Workspace      string    `json:"workspace,omitempty"`
	Repo           string    `json:"repo,omitempty"`
	Model          string    `json:"model"`
	ReasoningLevel string    `json:"reasoning_level,omitempty"`
	First          time.Time `json:"first"`
	Last           time.Time `json:"last"`
	Steps          int       `json:"steps"`
	Metered        int       `json:"metered_responses"`
	Input          *int64    `json:"input,omitempty"`
	CacheRead      *int64    `json:"cache_read,omitempty"`
	Output         *int64    `json:"output,omitempty"`
}

// brainSession is the per-conversation enumeration parsed from one AGY
// (Google Antigravity) brain transcript. Only step metadata, the model
// selection line, and token numerics are read; no other content/thinking
// field is ever inspected.
//
// Token sums are nil unless every metered line carried that field, so a
// session without metered lines reports tokens as UNKNOWN (nil), never
// zero. input_tokens is net uncached input, so Total = Input + CacheRead +
// Output.
type brainSession struct {
	ID        string
	First     time.Time
	Last      time.Time
	Steps     int
	Metered   int
	Malformed int
	Input     *int64
	CacheRead *int64
	Output    *int64
	// Models holds one entry per contiguous run of steps under one model
	// label, in transcript order. It is never empty for a parsed session.
	Models []brainModelSegment
}

// parseBrainTranscript streams one transcript.jsonl (or its
// transcript_full.jsonl mirror) and sums token fields from lines that
// carry them. initialModel defaults to unknownModel unless positive
// per-session evidence supplies one; a USER_INPUT line carrying a
// "Model Selection ... to <label>" change switches the active model for the
// steps that follow it. Malformed lines are counted and skipped without
// failing the file. It reports false when no line parses as a JSON object,
// i.e. the transcript is genuinely unparseable.
func parseBrainTranscript(path, id, initialModel, initialLevel string) (brainSession, bool) {
	s := brainSession{ID: id}
	f, err := os.Open(path)
	if err != nil {
		return s, false
	}
	defer f.Close()
	if initialModel == "" {
		initialModel = unknownModel
	}
	var inSum, cacheSum, outSum int64
	var inN, cacheN, outN int
	cur := &brainModelSegment{Model: initialModel, ReasoningLevel: initialLevel}
	segs := []brainModelSegment{}
	readLines(f, func(b []byte) {
		m := obj(b)
		if m == nil {
			s.Malformed++
			return
		}
		s.Steps++
		t := stamp(str(m, "created_at"))
		if !t.IsZero() {
			if s.First.IsZero() || t.Before(s.First) {
				s.First = t
			}
			if s.Last.IsZero() || t.After(s.Last) {
				s.Last = t
			}
		}
		// The model-selection line is the only content ever read: it names
		// the model the following steps ran under.
		if str(m, "type") == "USER_INPUT" {
			if model, level, ok := modelSelection(str(m, "content")); ok && (model != cur.Model || level != cur.ReasoningLevel) {
				// A switch before any step leaves no empty leading segment.
				if cur.Steps > 0 {
					segs = append(segs, *cur)
				}
				cur = &brainModelSegment{Model: model, ReasoningLevel: level}
			}
		}
		cur.Steps++
		if !t.IsZero() {
			if cur.First.IsZero() || t.Before(cur.First) {
				cur.First = t
			}
			if cur.Last.IsZero() || t.After(cur.Last) {
				cur.Last = t
			}
		}
		in, cache, out := field(m, "input_tokens"), field(m, "cache_read_tokens"), field(m, "output_tokens")
		if in == nil && cache == nil && out == nil {
			return
		}
		s.Metered++
		cur.Metered++
		if in != nil {
			inSum += *in
			inN++
			cur.Input = addPtr(cur.Input, *in)
			cur.inN++
		}
		if cache != nil {
			cacheSum += *cache
			cacheN++
			cur.CacheRead = addPtr(cur.CacheRead, *cache)
			cur.cacheN++
		}
		if out != nil {
			outSum += *out
			outN++
			cur.Output = addPtr(cur.Output, *out)
			cur.outN++
		}
	}, func(code string) {
		// Oversized/partial lines are skipped like malformed ones.
		// readLines is shared with the session-cache path, so its
		// EOF-with-content line stays unconsumed there; here the
		// dropped unterminated tail counts as malformed so Scan
		// surfaces parse_failure instead of silently losing it.
		if code == "oversized_line" || code == "partial_file" {
			s.Malformed++
		}
	})
	if s.Steps == 0 {
		return s, false
	}
	if s.Metered > 0 {
		if inN == s.Metered {
			s.Input = ptr(inSum)
		}
		if cacheN == s.Metered {
			s.CacheRead = ptr(cacheSum)
		}
		if outN == s.Metered {
			s.Output = ptr(outSum)
		}
	}
	segs = append(segs, *cur)
	// A segment's sums are nil unless every metered line in that segment
	// carried the field, so a partially metered segment never reports a
	// fabricated zero for the missing field.
	for i := range segs {
		if segs[i].inN != segs[i].Metered {
			segs[i].Input = nil
		}
		if segs[i].cacheN != segs[i].Metered {
			segs[i].CacheRead = nil
		}
		if segs[i].outN != segs[i].Metered {
			segs[i].Output = nil
		}
	}
	s.Models = segs
	return s, true
}

// addPtr accumulates n into *p, allocating on first use.
func addPtr(p *int64, n int64) *int64 {
	if p == nil {
		return ptr(n)
	}
	v := *p + n
	return &v
}

// modelSelection extracts the model label a USER_INPUT line switched to. The
// line reads either "Model Selection from None to Gemini 4 Argon (Medium)." or
// "Model Selection from Gemini 3.8 Flash (Medium) to Gemini 4 Argon (Medium).";
// the label is the text after the last " to " up to the sentence's period. A
// trailing " (High|Medium|Low)" is split off as the reasoning level so the
// model label stays stable ("Gemini 4 Argon") across level changes.
func modelSelection(content string) (model, level string, ok bool) {
	i := strings.Index(content, "Model Selection")
	if i < 0 {
		return "", "", false
	}
	rest := content[i+len("Model Selection"):]
	k := strings.Index(rest, " to ")
	if k < 0 {
		return "", "", false
	}
	// The label runs to the sentence's period, but a model name may itself
	// carry one ("Gemini 3.8 Flash"), so cutting at the first '.' truncates
	// the version. The sentence always ends with ". No need to comment" on a
	// model-selection line; fall back to the end of the line and then strip a
	// trailing period.
	label := rest[k+len(" to "):]
	if j := strings.Index(label, ". No need"); j >= 0 {
		label = label[:j]
	} else if j := strings.IndexAny(label, "\r\n"); j >= 0 {
		label = label[:j]
	}
	label = strings.TrimSpace(label)
	label = strings.TrimSuffix(label, ".")
	label = strings.Trim(label, "`\"'")
	label, level = splitReasoningLevel(label)
	if label == "" {
		return "", "", false
	}
	return label, level, true
}

// splitReasoningLevel separates a trailing " (High|Medium|Low)" from a model
// label so the model stays stable ("Gemini 4 Argon") across level changes.
func splitReasoningLevel(label string) (model, level string) {
	for _, l := range []string{"High", "Medium", "Low"} {
		if suffix := " (" + l + ")"; strings.HasSuffix(label, suffix) {
			return strings.TrimSpace(strings.TrimSuffix(label, suffix)), l
		}
	}
	return label, ""
}

type antigravityWorkspaceMeta struct {
	Workspace string
	Repo      string
}

func cleanWorkspacePath(ws string) string {
	ws = filepath.Clean(strings.TrimSpace(ws))
	if ws == "" || ws == "." || ws == "/" || ws == "/workspace" {
		return ""
	}
	return ws
}

// antigravityHistoryWorkspaces reads <geminiBase>/antigravity-cli/history.jsonl
// and <geminiBase>/antigravity/history.jsonl and maps each conversationId to
// its raw cleaned workspace path and normalized repository label. Only
// conversationId and workspace are decoded; prompt display text is never read.
func antigravityHistoryWorkspaces(geminiBase string) map[string]antigravityWorkspaceMeta {
	out := map[string]antigravityWorkspaceMeta{}
	var paths []string
	switch filepath.Base(geminiBase) {
	case "antigravity-cli", "antigravity":
		paths = []string{filepath.Join(geminiBase, "history.jsonl")}
	case "brain":
		paths = []string{filepath.Join(filepath.Dir(geminiBase), "history.jsonl")}
	default:
		paths = []string{
			filepath.Join(geminiBase, "antigravity-cli", "history.jsonl"),
			filepath.Join(geminiBase, "antigravity", "history.jsonl"),
		}
		if filepath.Base(geminiBase) != ".gemini" && filepath.Base(geminiBase) != "gemini" {
			paths = append(paths, filepath.Join(geminiBase, "history.jsonl"))
		}
	}
	for _, path := range paths {
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" {
				continue
			}
			var rec struct {
				ConversationID string `json:"conversationId"`
				Workspace      string `json:"workspace"`
			}
			if json.Unmarshal([]byte(line), &rec) != nil {
				continue
			}
			id := strings.TrimSpace(rec.ConversationID)
			ws := cleanWorkspacePath(rec.Workspace)
			repo := normalizeWorkspaceRepo(rec.Workspace)
			if id != "" && (ws != "" || repo != "") {
				if _, exists := out[id]; !exists {
					out[id] = antigravityWorkspaceMeta{Workspace: ws, Repo: repo}
				}
			}
		}
		f.Close()
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

var antigravityBrainRoots = []string{"antigravity-cli/brain", "antigravity/brain"}

func dirIdentity(st os.FileInfo) string {
	if sy, ok := st.Sys().(*syscall.Stat_t); ok {
		return fmt.Sprintf("%d:%d", sy.Dev, sy.Ino)
	}
	return fingerprint(st)
}

// scanAntigravityGemini scans both <geminiBase>/antigravity-cli/brain and
// <geminiBase>/antigravity/brain, deduplicating identical brain directories or
// conversation transcripts across the two roots and recording logical
// home-relative scanned vs absent root labels on c.
func scanAntigravityGemini(o Options, h Home, geminiBase string, statuslineModels map[string]string, seenConvIDs map[string]bool, c *Coverage, r *Result, warn func(string, string)) {
	geminiDir := filepath.Base(geminiBase)
	convWorkspaces := antigravityHistoryWorkspaces(geminiBase)
	// parseable counts sessions parsed before --since/--as-of filtering, so a
	// fully window-filtered store is not mislabelled unsupported below.
	parseable := 0
	found := 0
	seenBrainDirs := map[string]bool{}
	seenConvDirs := map[string]bool{}
	if seenConvIDs == nil {
		seenConvIDs = map[string]bool{}
	}

	relRoots := antigravityBrainRoots
	switch geminiDir {
	case "antigravity-cli", "antigravity":
		relRoots = []string{"brain"}
	case "brain":
		relRoots = []string{"."}
	default:
		if geminiDir != ".gemini" && geminiDir != "gemini" {
			if st, err := os.Lstat(filepath.Join(geminiBase, "brain")); err == nil && st.IsDir() && st.Mode()&os.ModeSymlink == 0 {
				relRoots = []string{"brain"}
			}
		}
	}

	for _, relRoot := range relRoots {
		brain := filepath.Join(geminiBase, filepath.FromSlash(relRoot))
		rootLabel := h.Label + "/" + geminiDir + "/" + relRoot
		st, err := os.Lstat(brain)
		if err != nil {
			if !os.IsNotExist(err) {
				warn("source_failure", h.Label+"/gemini")
			}
			c.AbsentRoots = append(c.AbsentRoots, rootLabel)
			continue
		}
		if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
			warn("source_failure", h.Label+"/gemini")
			c.AbsentRoots = append(c.AbsentRoots, rootLabel)
			continue
		}
		entries, err := os.ReadDir(brain)
		if err != nil {
			warn("source_failure", h.Label+"/gemini")
			c.AbsentRoots = append(c.AbsentRoots, rootLabel)
			continue
		}
		c.ScannedRoots = append(c.ScannedRoots, rootLabel)
		if brainID := dirIdentity(st); brainID != "" {
			if seenBrainDirs[brainID] {
				continue
			}
			seenBrainDirs[brainID] = true
		}

		for _, entry := range entries {
			if !entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
				continue
			}
			if entrySt, err := os.Lstat(filepath.Join(brain, entry.Name())); err == nil {
				if convDirID := dirIdentity(entrySt); convDirID != "" {
					if seenConvDirs[convDirID] {
						continue
					}
					seenConvDirs[convDirID] = true
				}
			}
			if seenConvIDs[entry.Name()] {
				parseable++
				continue
			}
			candidates := brainTranscriptCandidates(brain, entry.Name())
			if len(candidates) == 0 {
				continue
			}
			found++
			c.Files++
			initialModel, initialLevel := unknownModel, ""
			if rawModel := statuslineModels[entry.Name()]; rawModel != "" {
				if m, lvl := splitReasoningLevel(rawModel); m != "" {
					initialModel, initialLevel = m, lvl
				}
			}
			sess, ok := parseBrainTranscript(candidates[0], entry.Name(), initialModel, initialLevel)
			// A corrupt canonical (no parseable line, or only
			// malformed/unmetered fragments) must not defeat the
			// _full mirror: retry it when it exists and differs,
			// and prefer it when it yields metered steps.
			if len(candidates) > 1 && candidates[1] != candidates[0] && (!ok || sess.Metered == 0 && sess.Malformed > 0) {
				if alt, altOK := parseBrainTranscript(candidates[1], entry.Name(), initialModel, initialLevel); altOK && (!ok || alt.Metered > 0) {
					sess, ok = alt, true
				}
			}
			if !ok {
				c.Rejected++
				warn("parse_failure", h.Label+"/gemini")
				continue
			}
			// The session parsed, so the store is supported even if the
			// session is rejected below; only genuinely unparseable stores
			// are labelled unsupported.
			parseable++
			if sess.Malformed > 0 {
				warn("parse_failure", h.Label+"/gemini")
			}
			// Undated sessions are rejected like add() rejects zero-time
			// observations, regardless of metered status: a zero Time would
			// bypass --since/--as-of bounds and sort as year 1 downstream,
			// misattributing the session.
			if sess.Last.IsZero() {
				c.Rejected++
				warn("missing_identity_or_usage", h.Label+"/gemini")
				continue
			}
			seenConvIDs[entry.Name()] = true
			// One observation per model segment: a session that switched
			// models mid-conversation reports each model's own steps and
			// token sums instead of one "unknown" bucket. A single-model
			// session keeps the bare conversation id; a multi-model one
			// appends the segment index so every segment has a unique
			// request key while Session keeps the conversation identity.
			segs := sess.Models
			if len(segs) == 0 {
				segs = []brainModelSegment{{Model: unknownModel, First: sess.First, Last: sess.Last, Steps: sess.Steps, Metered: sess.Metered, Input: sess.Input, CacheRead: sess.CacheRead, Output: sess.Output}}
			}
			emitted := 0
			for i, seg := range segs {
				id := sess.ID
				if len(segs) > 1 {
					id = fmt.Sprintf("%s#%d", sess.ID, i+1)
				}
				at := seg.Last
				if at.IsZero() {
					at = sess.Last
				}
				meta := convWorkspaces[sess.ID]
				segRepo := meta.Repo
				if segRepo == "" {
					segRepo = h.Repo
				}
				segWorkspace := meta.Workspace
				x := Observation{Agent: "gemini", ID: id, Session: sess.ID, Time: at, Model: seg.Model, Provider: "unknown", Grain: "session", SourceKind: "gemini_antigravity_brain", Disposition: "included", Repo: segRepo, Home: h.Label, Source: rootLabel + "/" + sess.ID, IdentityKey: hashKey("gemini/" + seg.Model + "/" + id)}
				x.Tokens = Tokens{Input: observed(seg.Input), Output: observed(seg.Output), CacheRead: observed(seg.CacheRead), CacheWrite: observed(nil), Reasoning: observed(nil)}
				// input_tokens is the UNCACHED prompt: across 3357 of 3359
				// metered steps in the live corpus it is smaller than
				// cache_read_tokens, and input+cache tracks the previous
				// step's prompt+output, so the three fields do not overlap
				// and Total is their sum.
				x.Tokens.Total = total(x.Tokens.Input, x.Tokens.CacheRead, x.Tokens.Output)
				x.Steps = ptr(int64(seg.Steps))
				x.MeteredResponses = ptr(int64(seg.Metered))
				if !o.AsOf.IsZero() && !x.Time.IsZero() && x.Time.After(o.AsOf) {
					continue
				}
				if !o.Since.IsZero() && !x.Time.IsZero() && x.Time.Before(o.Since) {
					continue
				}
				emitted++
				r.Observations = append(r.Observations, x)
				r.AntigravitySegments = append(r.AntigravitySegments, AntigravitySegment{
					Session: sess.ID, Workspace: segWorkspace, Repo: segRepo, Model: seg.Model, ReasoningLevel: seg.ReasoningLevel,
					First: seg.First, Last: at, Steps: seg.Steps, Metered: seg.Metered,
					Input: seg.Input, CacheRead: seg.CacheRead, Output: seg.Output,
				})
			}
			if emitted == 0 {
				continue
			}
			c.Read++
			c.Units++
			if !sess.First.IsZero() && (c.First == nil || sess.First.Before(*c.First)) {
				t := sess.First
				c.First = &t
			}
			if !sess.Last.IsZero() && (c.Last == nil || sess.Last.After(*c.Last)) {
				t := sess.Last
				c.Last = &t
			}
		}
	}
	if parseable == 0 {
		c.Status = "unsupported"
		c.Units = found
		if entries, e := os.ReadDir(geminiBase); e == nil && len(entries) > 0 {
			warn("unsupported_store", h.Label+"/gemini")
		}
		if c.Units > 0 {
			warn("tokens_unavailable", h.Label+"/gemini")
		}
	}
}

func normalizeWorkspaceRepo(ws string) string {
	ws = cleanWorkspacePath(ws)
	if ws == "" {
		return ""
	}
	slash := filepath.ToSlash(ws)
	for _, marker := range []string{"/code/", "/projects/"} {
		if idx := strings.Index(slash, marker); idx >= 0 {
			rest := strings.TrimPrefix(slash[idx+1:], "/")
			parts := strings.SplitN(rest, "/", 3)
			if len(parts) >= 2 && parts[1] != "" {
				return parts[0] + "/" + parts[1]
			}
		}
	}
	if strings.HasSuffix(slash, "/.dotfiles") {
		return "dotfiles"
	}
	return filepath.Base(ws)
}

// brainTranscriptCandidates returns the existing transcript files for one
// conversation in preference order: canonical transcript.jsonl first,
// then its transcript_full.jsonl mirror. Callers read at most one
// successfully parsed candidate, so paired files never double-count.
func brainTranscriptCandidates(brain, conversation string) []string {
	out := []string{}
	for _, name := range []string{"transcript.jsonl", "transcript_full.jsonl"} {
		p := filepath.Join(brain, conversation, ".system_generated", "logs", name)
		if fi, err := os.Lstat(p); err == nil && fi.Mode().IsRegular() && fi.Mode()&os.ModeSymlink == 0 {
			out = append(out, p)
		}
	}
	return out
}
