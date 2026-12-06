package local

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// unknownModel is the model label used when neither the home's
// antigravity-cli/settings.json nor a transcript model-selection line names
// one. It is a literal, never a guess: an unattributed model stays unknown.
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
// zero. Whether input_tokens already includes cache_read_tokens is
// unverified upstream, so no combined Total is derived from these sums.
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
// carry them. initialModel is the model the home's settings.json names (or
// unknownModel); a USER_INPUT line carrying a "Model Selection ... to <label>"
// change switches the active model for the steps that follow it. Malformed
// lines are counted and skipped without failing the file. It reports false
// when no line parses as a JSON object, i.e. the transcript is genuinely
// unparseable.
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

// antigravitySettingsModel reads the model a home's antigravity-cli settings
// name as the session default. A missing or unreadable file, or one without a
// model field, yields unknownModel: the initial model is never guessed.
func antigravitySettingsModel(geminiBase string) (model, level string) {
	data, err := os.ReadFile(filepath.Join(geminiBase, "antigravity-cli", "settings.json"))
	if err != nil {
		return unknownModel, ""
	}
	var doc map[string]json.RawMessage
	if json.Unmarshal(data, &doc) != nil {
		return unknownModel, ""
	}
	label := strings.TrimSpace(str(doc, "model"))
	if label == "" {
		return unknownModel, ""
	}
	model, level = splitReasoningLevel(label)
	return model, level
}

// antigravityHistoryWorkspaces reads <geminiBase>/antigravity-cli/history.jsonl
// and maps each conversationId to its normalized repository label. Only
// conversationId and workspace are decoded; prompt display text is never read.
func antigravityHistoryWorkspaces(geminiBase string) map[string]string {
	f, err := os.Open(filepath.Join(geminiBase, "antigravity-cli", "history.jsonl"))
	if err != nil {
		return nil
	}
	defer f.Close()

	out := map[string]string{}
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
		repo := normalizeWorkspaceRepo(rec.Workspace)
		if id != "" && repo != "" {
			out[id] = repo
		}
	}
	return out
}

func normalizeWorkspaceRepo(ws string) string {
	ws = filepath.Clean(strings.TrimSpace(ws))
	if ws == "" || ws == "." || ws == "/" || ws == "/workspace" {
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
