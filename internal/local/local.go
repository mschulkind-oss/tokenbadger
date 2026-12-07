// Package local reads known agent accounting files without reading transcript content into its results.
package local

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/config"
)

const maxLine = 8 << 20

type Home struct {
	Issue    string `json:"-"`
	Path     string `json:"-"`
	Repo     string `json:"repo"`
	Label    string `json:"label"`
	Explicit bool   `json:"-"`
}
type Options struct {
	PerformanceDirs []string
	PerformanceRepo string
	// MaxFiles lowers the per-store recognized-file budget; zero uses 100,000.
	MaxFiles int
	// Workers sizes the S1 session-file pool: <=0 selects GOMAXPROCS capped
	// at 8, and 1 forces the legacy serial scan.
	Workers    int
	CacheDir   string
	Revalidate bool
	Homes      []Home
	NoDefaults bool
	AsOf       time.Time
	Since      time.Time
	Repo       string // Exact repo label or basename, selected before reading stores.
	Agent      string // Optional agent selector.
}
type Token struct {
	Value    *int64 `json:"value"`
	Fidelity string `json:"fidelity"`
}
type Tokens struct {
	Input      Token `json:"input"`
	Output     Token `json:"output"`
	CacheRead  Token `json:"cache_read"`
	CacheWrite Token `json:"cache_write"`
	Reasoning  Token `json:"reasoning"`
	Total      Token `json:"total"`
}
type Observation struct {
	// IdentityKey groups evidence views; ambiguous_identity views are never additive.
	IdentityKey string    `json:"identity_key"`
	Disposition string    `json:"disposition"`
	SourceKind  string    `json:"source_kind"`
	Grain       string    `json:"grain"`
	Agent       string    `json:"agent"`
	Repo        string    `json:"repo"`
	Model       string    `json:"model"`
	Provider    string    `json:"provider"`
	Time        time.Time `json:"time"`
	Tokens      Tokens    `json:"tokens"`
	// Premium is a premium-request count, not USD, and Copilot reports it
	// fractionally (e.g. 719.99), so it is kept as a float.
	Premium *float64 `json:"premium_requests,omitempty"`
	// Steps and MeteredResponses are set only for session-grain
	// observations (gemini/antigravity brain transcripts): total parsed
	// steps and how many of them carried token fields.
	Steps                         *int64             `json:"steps,omitempty"`
	MeteredResponses              *int64             `json:"metered_responses,omitempty"`
	ActualUSD                     *string            `json:"actual_usd"`
	Performance                   *Performance       `json:"performance,omitempty"`
	TokStats                      *TokStats          `json:"tokstats,omitempty"`
	RequestedSettings             *RequestedSettings `json:"requested_settings,omitempty"`
	MessageRequestedThinkingLevel *MessageThinking   `json:"message_requested_thinking_level,omitempty"`
	// ID and Home are internal matching keys. Callers must not serialize these fields.
	ID      string `json:"-"`
	Session string `json:"-"`
	Home    string `json:"-"`
	Source  string `json:"-"`
}
type Coverage struct {
	Status        string     `json:"status"`
	SDKUnits      int        `json:"sdk_evidence_views"`
	WorkflowUnits int        `json:"workflow_units"`
	Agent         string     `json:"agent"`
	Root          string     `json:"root"`
	Stores        int        `json:"stores"`
	Files         int        `json:"files"`
	Read          int        `json:"read"`
	Rejected      int        `json:"rejected"`
	Units         int        `json:"units"`
	First         *time.Time `json:"first,omitempty"`
	Last          *time.Time `json:"last,omitempty"`
}
type Warning struct {
	Code   string `json:"code"`
	Source string `json:"source"`
	Count  int    `json:"count"`
}
type Result struct {
	CoreEvidence
	replayKeys           []string
	conflictedIdentities map[string]bool
	Collection           Collection       `json:"collection"`
	SDKObservations      []SDKObservation `json:"sdk_observations"`
	Evidence             EvidenceCoverage `json:"evidence_coverage"`
	WorkflowAgents       []WorkflowAgent  `json:"workflow_agents"`
	Observations         []Observation    `json:"observations"`
	// AntigravitySegments is the per-model attribution evidence behind the
	// gemini/antigravity session observations: one entry per contiguous run of
	// steps under one model label, with its own time span and token sums. It is
	// the join input for quota edge attribution (quota.AttributeAntigravity).
	AntigravitySegments []AntigravitySegment `json:"antigravity_segments,omitempty"`
	Coverage            []Coverage           `json:"coverage"`
	Warnings            []Warning            `json:"warnings"`
	Duplicates          int                  `json:"duplicates"`
	Conflicts           int                  `json:"conflicts"`
}

func observed(n *int64) Token {
	if n == nil {
		return Token{Fidelity: "unavailable"}
	}
	return Token{Value: n, Fidelity: "observed"}
}
func ptr(n int64) *int64 { return &n }
func field(m map[string]json.RawMessage, k string) *int64 {
	var n int64
	if strings.TrimSpace(string(m[k])) == "null" || jsonUnmarshal(m[k], &n) != nil || n < 0 {
		return nil
	}
	return &n
}

// fieldFloat reads a non-negative fractional count. Copilot's
// totalPremiumRequests is a float (e.g. 719.99); reading it as int64 would
// discard the whole value rather than round it.
func fieldFloat(m map[string]json.RawMessage, k string) *float64 {
	var n float64
	if strings.TrimSpace(string(m[k])) == "null" || jsonUnmarshal(m[k], &n) != nil || n < 0 {
		return nil
	}
	return &n
}
func str(m map[string]json.RawMessage, k string) string {
	var s string
	_ = jsonUnmarshal(m[k], &s)
	return s
}
func obj(b json.RawMessage) map[string]json.RawMessage {
	var m map[string]json.RawMessage
	_ = jsonUnmarshal(b, &m)
	return m
}
func stamp(s string) time.Time { t, _ := time.Parse(time.RFC3339Nano, s); return t.UTC() }
func total(parts ...Token) Token {
	var n int64
	for _, p := range parts {
		if p.Value == nil {
			return observed(nil)
		}
		n += *p.Value
	}
	return observed(&n)
}
func label(s string) string {
	if s == "" {
		return "unknown"
	}
	return s
}
func extractActualUSD(u map[string]json.RawMessage) *string {
	if len(u) == 0 {
		return nil
	}
	if pRaw, ok := u["provider"]; ok && len(pRaw) > 0 {
		p := obj(pRaw)
		if rRaw, ok := p["raw"]; ok && len(rRaw) > 0 {
			raw := obj(rRaw)
			if cRaw, ok := raw["cost"]; ok && len(cRaw) > 0 && string(cRaw) != "null" {
				var cost float64
				if jsonUnmarshal(cRaw, &cost) == nil && cost >= 0 {
					s := strconv.FormatFloat(cost, 'f', -1, 64)
					return &s
				}
				var sCost string
				if jsonUnmarshal(cRaw, &sCost) == nil && sCost != "" {
					return &sCost
				}
			}
		}
	}
	if cRaw, ok := u["cost"]; ok && len(cRaw) > 0 && string(cRaw) != "null" {
		var cost float64
		if jsonUnmarshal(cRaw, &cost) == nil && cost >= 0 {
			s := strconv.FormatFloat(cost, 'f', -1, 64)
			return &s
		}
		c := obj(cRaw)
		if totRaw, ok := c["total"]; ok && len(totRaw) > 0 && string(totRaw) != "null" {
			if jsonUnmarshal(totRaw, &cost) == nil && cost >= 0 {
				s := strconv.FormatFloat(cost, 'f', -1, 64)
				return &s
			}
			var sCost string
			if jsonUnmarshal(totRaw, &sCost) == nil && sCost != "" {
				return &sCost
			}
		}
	}
	return nil
}

// DefaultHomes returns the configured session roots expanded into concrete
// agent-home roots, without opening any session files. Roots come from
// quota.session_roots / collector.session_roots / TOKENBADGER_SESSION_ROOTS; a
// configured root absent on this host is kept as a reportable missing-root
// warning (and surfaced in coverage when explicitly configured) instead of
// being dropped silently. See config.DefaultSessionRoots for the built-in
// default, which names both the host and jail layouts.
func DefaultHomes() []Home {
	cfg := collectorConfig()
	roots := config.ResolveSessionRoots(cfg)
	explicit := config.SessionRootsOrigin(cfg) != config.RootsOriginDefault
	homes := []Home{}
	for _, r := range roots {
		if !r.Exists {
			issue := "missing_default_root"
			if explicit {
				issue = "source_failure"
			}
			homes = append(homes, Home{Issue: issue, Label: "collector/" + r.Path, Explicit: explicit})
			continue
		}
		homes = append(homes, HomesFromRoots([]string{r.Path})...)
	}
	return homes
}

// collectorConfig loads the user configuration without creating it, falling
// back to built-in defaults when the file is absent or unreadable.
func collectorConfig() *config.UserConfig {
	if path, err := config.DefaultConfigPath(); err == nil {
		if cfg, err := config.LoadUserConfig(path); err == nil {
			return cfg
		}
	}
	return config.DefaultUserConfig()
}

// HomesFromRoots expands each existing collector root into concrete agent
// homes. A root may hold agent-configuration homes ($HOME/.claude), workspace
// homes (.yolo/home, .yolo/unified-home, and .pi), yolo setup homes
// (.yolo/setups/<name>/home), a dotfiles repo (.dotfiles), and
// code/projects/workspaces repo trees whose .yolo/home, .yolo/unified-home,
// .pi, setup homes, and declared worktrees are scanned. Derived homes that are
// absent are skipped; only the roots themselves are reported as missing (by
// DefaultHomes) when they do not exist.
func HomesFromRoots(roots []string) []Home {
	userHome, _ := os.UserHomeDir()
	homes := []Home{}
	for _, root := range roots {
		homes = append(homes, rootHomes(root, userHome)...)
	}
	return homes
}

// rootHomes expands one existing root. Agent-configuration dotdirs are labelled
// host/<agent> unless the root is the process user's own home, which is local.
func rootHomes(root, userHome string) []Home {
	label := filepath.Base(root)
	repo, role := "LOCAL", "local"
	if filepath.Clean(root) != filepath.Clean(userHome) {
		repo, role = "HOST", "host"
	}
	homes := []Home{}
	for _, name := range []string{"claude", "codex", "pi", "gemini", "copilot", "opencode"} {
		p := filepath.Join(root, "."+name)
		if isDir(p) {
			homes = append(homes, Home{Path: p, Repo: repo, Label: role + "/" + name})
		}
	}
	if p := filepath.Join(root, ".yolo", "home"); isDir(p) {
		homes = append(homes, Home{Path: p, Repo: "LOCAL", Label: label + "-home"})
	}
	if p := filepath.Join(root, ".yolo", "unified-home"); isDir(p) {
		homes = append(homes, Home{Path: p, Repo: "LOCAL", Label: label + "-unified-home"})
	}
	if p := filepath.Join(root, ".dotfiles", ".yolo", "home"); isDir(p) {
		homes = append(homes, Home{Path: p, Repo: "DOTFILES", Label: "dotfiles"})
	}
	if p := filepath.Join(root, ".dotfiles", ".yolo", "unified-home"); isDir(p) {
		homes = append(homes, Home{Path: p, Repo: "DOTFILES", Label: "dotfiles-unified"})
	}
	if p := filepath.Join(root, ".dotfiles", ".pi"); isDir(p) {
		homes = append(homes, Home{Path: p, Repo: "DOTFILES", Label: "dotfiles/repo-pi"})
	}
	// yolo setup homes: .yolo/setups/<name>/home and
	// .dotfiles/.yolo/setups/<name>/home. The Muse Code client keeps its
	// sessions under these homes, and yolo binds its own agent homes there,
	// so they are scanned like any other home.
	homes = append(homes, setupHomes(filepath.Join(root, ".yolo", "setups"), "LOCAL", label)...)
	homes = append(homes, setupHomes(filepath.Join(root, ".dotfiles", ".yolo", "setups"), "DOTFILES", label)...)
	// workspaces holds yolo workspaces, which carry a `.yolo/home` like any
	// repo checkout and keep their agent stores there.
	for _, group := range []string{"code", "projects", "workspaces"} {
		homes = append(homes, repoGroupHomes(filepath.Join(root, group), group)...)
	}
	homes = append(homes, worktreeHomes(root, "LOCAL")...)
	return homes
}

// repoGroupHomes expands the repo trees under one code/projects/workspaces
// group directory, skipping a group that is absent on this host.
func repoGroupHomes(groupDir, group string) []Home {
	homes := []Home{}
	dirs, err := os.ReadDir(groupDir)
	if err != nil {
		if !os.IsNotExist(err) {
			homes = append(homes, Home{Label: group, Issue: "discovery_failure"})
		}
		return homes
	}
	if len(dirs) > 512 {
		homes = append(homes, Home{Label: group, Issue: "discovery_bound"})
		dirs = dirs[:512]
	}
	for _, d := range dirs {
		if strings.HasPrefix(d.Name(), ".") {
			continue
		}
		repo := filepath.Join(groupDir, d.Name())
		// A repository may be a symlink to a directory: a host that relocates
		// repos to another filesystem and links them back under ~/code keeps
		// the same repo. Its stores may not be links; isDir below still rejects
		// a symlinked .yolo/home or .pi.
		if !d.IsDir() {
			if st, err := os.Stat(repo); err != nil || !st.IsDir() {
				continue
			}
		}
		label := group + "/" + d.Name()
		homes = append(homes, worktreeHomes(repo, label)...)
		for _, sub := range []struct {
			dir   string
			label string
		}{
			{"home", label},
			{"unified-home", label + "-unified"},
		} {
			if p := filepath.Join(repo, ".yolo", sub.dir); isDir(p) {
				homes = append(homes, Home{Path: p, Repo: label, Label: sub.label})
			}
		}
		// A repo that runs yolo keeps its setup homes under its own .yolo, the
		// same shape a root does. Skipping them hid every AGY brain transcript
		// in a repo that has no `.yolo/home` of its own.
		homes = append(homes, setupHomes(filepath.Join(repo, ".yolo", "setups"), label, label)...)
		homes = append(homes, setupHomes(filepath.Join(repo, ".dotfiles", ".yolo", "setups"), "DOTFILES", label)...)
		if p := filepath.Join(repo, ".pi"); isDir(p) {
			homes = append(homes, Home{Path: p, Repo: label, Label: label + "/repo-pi"})
		}
	}
	return homes
}

// setupHomes expands one `.yolo/setups` directory into the agent homes of the
// setups inside it: `<setups>/<name>/home`. A missing or unreadable directory
// yields nothing, so a root or repo without setups is not an error.
func setupHomes(baseDir, repo, label string) []Home {
	if !isDir(baseDir) {
		return nil
	}
	entries, err := os.ReadDir(baseDir)
	if err != nil {
		return nil
	}
	var homes []Home
	for _, e := range entries {
		if !e.IsDir() || e.Type()&os.ModeSymlink != 0 {
			continue
		}
		p := filepath.Join(baseDir, e.Name(), "home")
		if isDir(p) {
			homes = append(homes, Home{Path: p, Repo: repo, Label: label + "-setup-" + e.Name()})
		}
	}
	return homes
}

// isDir reports whether path is a real directory (not a symlink).
func isDir(path string) bool {
	st, err := os.Lstat(path)
	return err == nil && st.IsDir() && st.Mode()&os.ModeSymlink == 0
}

// Scan reads only recognized usage paths. Missing default roots warn; missing explicit roots fail as source warnings.
func Scan(o Options) Result {
	r := Result{conflictedIdentities: map[string]bool{}, Observations: []Observation{}, Coverage: []Coverage{}, Warnings: []Warning{}}
	r.Collection = Collection{VerifiedAt: o.AsOf}
	if o.CacheDir != "" && !privateCache(o.CacheDir) {
		r.Warnings = append(r.Warnings, Warning{Code: "cache_unavailable", Source: "cache", Count: 1})
		o.CacheDir = ""
	}
	fileLimit := 100000
	if o.MaxFiles > 0 && o.MaxFiles < fileLimit {
		fileLimit = o.MaxFiles
	}
	homes := o.Homes
	if !o.NoDefaults {
		homes = append(DefaultHomes(), homes...)
	}
	seen := map[string]Observation{}
	gen := map[string][]string{}
	warnings := map[string]int{}
	storesSeen := map[string]bool{}
	warn := func(code, src string) { warnings[code+"|"+src]++ }
	for _, h := range homes {
		if h.Issue != "" {
			warn(h.Issue, h.Label)
			if h.Explicit {
				r.Coverage = append(r.Coverage, Coverage{
					Agent:  "session_root",
					Root:   h.Label,
					Status: "missing",
				})
			}
			continue
		}
		if o.Repo != "" && h.Repo != o.Repo && filepath.Base(h.Repo) != o.Repo {
			continue
		}
		if h.Label == "" {
			h.Label = "explicit"
		}
		if h.Repo == "" {
			h.Repo = "LOCAL"
		}
		root := filepath.Clean(h.Path)
		info, err := os.Lstat(root)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			code := "missing_default_root"
			if h.Explicit || err != nil && !os.IsNotExist(err) {
				code = "source_failure"
			}
			warn(code, h.Label)
			continue
		}
		// An explicit root may itself be an agent configuration directory.
		bases := []struct{ agent, path string }{}
		for _, name := range []string{"claude", "claude-projects", "codex", "pi", "copilot", "gemini", "opencode", "muse"} {
			if name == "muse" {
				// Muse Code client sessions live under local/share/muse/sessions
				// (and .local/share on a host home), not a dotdir named muse.
				for _, p := range []string{
					filepath.Join(root, "local", "share", "muse", "sessions"),
					filepath.Join(root, ".local", "share", "muse", "sessions"),
				} {
					bases = append(bases, struct{ agent, path string }{name, p})
				}
				continue
			}
			p := filepath.Join(root, name)
			if name == "copilot" {
				p = filepath.Join(p, "session-state")
			}
			if filepath.Base(root) == "."+name || filepath.Base(root) == name {
				p = root
				if name == "copilot" {
					p = filepath.Join(root, "session-state")
				}
			}
			bases = append(bases, struct{ agent, path string }{name, p})
			if filepath.Base(root) != "."+name {
				dot := filepath.Join(root, "."+name)
				if name == "copilot" {
					dot = filepath.Join(dot, "session-state")
				}
				bases = append(bases, struct{ agent, path string }{name, dot})
			}
		}
		bases = append(bases, struct{ agent, path string }{"copilot", filepath.Join(root, "copilot-sessions")})
		for _, base := range bases {
			if o.Agent != "" && base.agent != o.Agent {
				continue
			}
			c := Coverage{Agent: base.agent, Root: h.Label, Status: "available"}
			st, e := os.Lstat(base.path)
			if e != nil {
				if !os.IsNotExist(e) {
					warn("source_failure", h.Label+"/"+base.agent)
				}
				continue
			}
			if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
				warn("source_failure", h.Label+"/"+base.agent)
				continue
			}
			identity := fingerprint(st)
			if sy, ok := st.Sys().(*syscall.Stat_t); ok {
				identity = fmt.Sprintf("%s:%d:%d", base.agent, sy.Dev, sy.Ino)
			}
			if storesSeen[identity] {
				continue
			}
			storesSeen[identity] = true
			c.Stores = 1
			if base.agent == "opencode" {
				c.Status = "unsupported"
				warn("unsupported_store", h.Label+"/opencode")
				r.Coverage = append(r.Coverage, c)
				continue
			}
			if base.agent == "gemini" {
				// AGY brain transcripts carry per-step token numerics;
				// parse them as session-grain observations. Stores with
				// no parseable brain transcript keep the unsupported
				// labelling below.
				brain := filepath.Join(base.path, "antigravity-cli", "brain")
				// The home's settings name the model a session starts under;
				// a transcript model-selection line switches it mid-session.
				initialModel, initialLevel := antigravitySettingsModel(base.path)
				convRepos := antigravityHistoryWorkspaces(base.path)
				entries, err := os.ReadDir(brain)
				if err != nil && !os.IsNotExist(err) {
					warn("source_failure", h.Label+"/gemini")
				}
				// parseable counts sessions parsed before --since/--as-of
				// filtering, so a fully window-filtered store is not
				// mislabelled unsupported below.
				parseable := 0
				found := 0
				for _, entry := range entries {
					if !entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
						continue
					}
					candidates := brainTranscriptCandidates(brain, entry.Name())
					if len(candidates) == 0 {
						continue
					}
					found++
					c.Files++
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
					// The session parsed, so the store is supported even
					// if the session is rejected below; only genuinely
					// unparseable stores are labelled unsupported.
					parseable++
					if sess.Malformed > 0 {
						warn("parse_failure", h.Label+"/gemini")
					}
					// Undated sessions are rejected like add() rejects
					// zero-time observations, regardless of metered status:
					// a zero Time would bypass --since/--as-of bounds and
					// sort as year 1 downstream, misattributing the session.
					if sess.Last.IsZero() {
						c.Rejected++
						warn("missing_identity_or_usage", h.Label+"/gemini")
						continue
					}
					// One observation per model segment: a session that
					// switched models mid-conversation reports each model's
					// own steps and token sums instead of one "unknown"
					// bucket. A single-model session keeps the bare
					// conversation id; a multi-model one appends the segment
					// index so every segment has a unique request key while
					// Session keeps the conversation identity.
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
						segRepo := convRepos[sess.ID]
						if segRepo == "" {
							segRepo = h.Repo
						}
						x := Observation{Agent: "gemini", ID: id, Session: sess.ID, Time: at, Model: seg.Model, Provider: "unknown", Grain: "session", SourceKind: "gemini_antigravity_brain", Disposition: "included", Repo: segRepo, Home: h.Label, Source: h.Label + "/gemini/antigravity-cli/brain/" + sess.ID, IdentityKey: hashKey("gemini/" + seg.Model + "/" + id)}
						// No Total: whether input_tokens includes
						// cache_read_tokens is unverified, so summing them
						// could double-count; the fields stay separate.
						x.Tokens = Tokens{Input: observed(seg.Input), Output: observed(seg.Output), CacheRead: observed(seg.CacheRead), CacheWrite: observed(nil), Reasoning: observed(nil)}
						// input_tokens is the UNCACHED prompt: across 3357 of
						// 3359 metered steps in the live corpus it is smaller
						// than cache_read_tokens, and input+cache tracks the
						// previous step's prompt+output, so the three fields do
						// not overlap and Total is their sum.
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
							Session: sess.ID, Repo: segRepo, Model: seg.Model, ReasoningLevel: seg.ReasoningLevel,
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
				if parseable == 0 {
					c.Status = "unsupported"
					c.Units = found
					if entries, e := os.ReadDir(base.path); e == nil && len(entries) > 0 {
						warn("unsupported_store", h.Label+"/gemini")
					}
					if c.Units > 0 {
						warn("tokens_unavailable", h.Label+"/gemini")
					}
				}
				r.Coverage = append(r.Coverage, c)
				continue
			}
			tasks := []sessionTask{}
			_ = filepath.WalkDir(base.path, func(path string, d os.DirEntry, e error) error {
				if e != nil {
					warn("source_failure", h.Label+"/"+base.agent)
					return nil
				}
				if d.Type()&os.ModeSymlink != 0 {
					if d.IsDir() {
						return filepath.SkipDir
					}
					return nil
				}
				if d.IsDir() {
					rel, _ := filepath.Rel(base.path, path)
					parts := strings.Split(filepath.ToSlash(rel), "/")
					if len(parts) > 20 {
						warn("discovery_bound", h.Label+"/"+base.agent)
						return filepath.SkipDir
					}
					if rel != "." && ((base.agent == "claude" && parts[0] != "projects") || (base.agent == "codex" && parts[0] != "sessions")) {
						return filepath.SkipDir
					}
					if base.agent == "pi" && parts[0] == "workflows" && len(parts) > 1 && parts[1] != "projects" && parts[1] != "runs" {
						return filepath.SkipDir
					}
					if d.Name() == "node_modules" || d.Name() == ".git" || d.Name() == "cache" || d.Name() == "packages" {
						return filepath.SkipDir
					}
					if base.agent == "pi" && parts[0] == "workflows" && len(parts) > 3 && parts[1] == "projects" && parts[3] != "runs" {
						return filepath.SkipDir
					}
					if base.agent == "pi" && parts[0] == "subagents" && len(parts) > 1 && parts[1] != "artifacts" {
						return filepath.SkipDir
					}
					// Do not traverse installed packages or caches in Pi homes.
					if base.agent == "pi" {
						rel, _ := filepath.Rel(base.path, path)
						parts := strings.Split(filepath.ToSlash(rel), "/")
						if rel != "." && parts[0] != "workflows" && parts[0] != "subagents" && (parts[0] != "agent" || len(parts) > 1 && parts[1] != "sessions") {
							return filepath.SkipDir
						}
					}
					return nil
				}
				rel, _ := filepath.Rel(base.path, path)
				isWorkflow := base.agent == "pi" && workflowPath(rel)
				if !isWorkflow && !accepted(base.agent, rel) {
					return nil
				}
				if c.Files >= fileLimit {
					warn("discovery_bound", h.Label+"/"+base.agent)
					return filepath.SkipAll
				}
				c.Files++
				if isWorkflow {
					a, e := cachedWorkflow(path, h, o, &r.Collection)
					if e != nil {
						c.Rejected++
						warn("workflow_failure", h.Label+"/pi")
					} else {
						c.Read++
						c.WorkflowUnits += len(a.Agents)
						c.SDKUnits += len(a.SDK)
						r.WorkflowAgents = append(r.WorkflowAgents, a.Agents...)
						r.SDKObservations = append(r.SDKObservations, a.SDK...)
						r.Evidence.Workflows++
						if a.EvidencePresent {
							r.Evidence.RecordedWorkflows++
						}
						r.replayKeys = append(r.replayKeys, a.ReplayKeys...)
						for _, code := range a.Diagnostics {
							warn(code, h.Label+"/pi")
						}
					}
					return nil
				}
				tasks = append(tasks, sessionTask{home: h, agent: base.agent, rel: rel, path: path, source: h.Label + "/" + base.agent + "/" + rel})
				return nil
			})
			// S1: per-file consume lives in runSessionFile (pool.go).
			// Files are parsed concurrently, then merged in sorted path
			// order through the serial add() dedup state, preserving the
			// legacy discovery order exactly. Workflow journals were
			// already handled serially above; their chains stay serial.
			if len(tasks) > 0 {
				sort.Slice(tasks, func(i, j int) bool { return tasks[i].path < tasks[j].path })
				// Incremental skip: unchanged files reuse their stored
				// sidecar partials without reading the file; changed
				// files parse and refresh their sidecars. Every partial
				// — reused or fresh — replays through mergeFilePartials
				// in sorted path order, so the conflict closure (gen
				// windows, better() tiebreaks, retro-flips) matches a
				// full scan exactly.
				partials, hits := scanPartials(o, tasks)
				r.Collection.PartialsReused += hits
				mergeFilePartials(partials, &c, &r, seen, gen, warn, o.AsOf)
			}
			if c.Rejected > 0 {
				c.Status = "partial"
			}
			r.Coverage = append(r.Coverage, c)
		}
	}
	for _, v := range seen {
		if r.conflictedIdentities[v.IdentityKey] {
			v.Disposition = "ambiguous_identity"
		}
		r.Observations = append(r.Observations, v)
	}
	sort.Slice(r.Observations, func(i, j int) bool {
		a, b := r.Observations[i], r.Observations[j]
		if a.Time != b.Time {
			return a.Time.Before(b.Time)
		}
		return a.Agent+a.Repo+a.Model+a.ID < b.Agent+b.Repo+b.Model+b.ID
	})
	reconcileWorkflows(&r, warn, o)
	reconcileSDK(&r, o, warn)
	scanCore(&r, o, warn)
	sort.Slice(r.WorkflowAgents, func(i, j int) bool { return r.WorkflowAgents[i].AgentKey < r.WorkflowAgents[j].AgentKey })
	sort.Slice(r.Coverage, func(i, j int) bool { a, b := r.Coverage[i], r.Coverage[j]; return a.Root+a.Agent < b.Root+b.Agent })
	for key, n := range warnings {
		parts := strings.SplitN(key, "|", 2)
		r.Warnings = append(r.Warnings, Warning{parts[0], parts[1], n})
	}
	sort.Slice(r.Warnings, func(i, j int) bool { a, b := r.Warnings[i], r.Warnings[j]; return a.Code+a.Source < b.Code+b.Source })
	for i := range r.Coverage {
		c := &r.Coverage[i]
		if c.Status == "unsupported" {
			continue
		}
		for _, w := range r.Warnings {
			if w.Code != "missing_default_root" && (w.Source == c.Root+"/"+c.Agent || w.Source == c.Agent) {
				c.Status = "partial"
			}
		}
	}
	reused := r.Collection.Reused + r.Collection.PartialsReused
	parsed := r.Collection.Parsed
	switch {
	case reused == 0 && parsed == 0:
		r.Collection.Mode = "empty"
	case reused == 0:
		r.Collection.Mode = "fresh"
	case parsed == 0:
		r.Collection.Mode = "cached"
	default:
		r.Collection.Mode = "incremental"
	}
	return r
}
func accepted(agent, rel string) bool {
	parts := strings.Split(filepath.ToSlash(rel), "/")
	if len(parts) < 2 {
		return false
	}
	last := parts[len(parts)-1]
	switch agent {
	case "claude", "claude-projects":
		return parts[0] == "projects" && strings.HasSuffix(last, ".jsonl") || agent == "claude-projects" && strings.HasSuffix(last, ".jsonl")
	case "pi":
		if strings.Contains(filepath.ToSlash(rel), "subagent-artifacts/") || parts[0] == "subagents" {
			return strings.HasSuffix(last, "_transcript.jsonl")
		}
		return (parts[0] == "agent" && len(parts) > 2 && parts[1] == "sessions" || parts[0] == "workflows" && strings.Contains(filepath.ToSlash(rel), "/session.jsonl")) && strings.HasSuffix(last, ".jsonl")
	case "codex":
		return parts[0] == "sessions" && strings.HasSuffix(last, ".jsonl")
	case "copilot":
		return last == "events.jsonl" && len(parts) == 2
	case "muse":
		return last == "session.jsonl"
	}
	return false
}
func readLines(f *os.File, consume func([]byte), warn func(string)) {
	// 256 KB buffer matches the core session path (core.go readCoreStream).
	rd := bufio.NewReaderSize(f, 256<<10)
	for {
		line, e := rd.ReadSlice('\n')
		if errors.Is(e, bufio.ErrBufferFull) {
			var rest []byte
			rest = append(rest, line...)
			for errors.Is(e, bufio.ErrBufferFull) && len(rest) <= maxLine {
				line, e = rd.ReadSlice('\n')
				rest = append(rest, line...)
			}
			if len(rest) > maxLine {
				warn("oversized_line")
				for errors.Is(e, bufio.ErrBufferFull) {
					_, e = rd.ReadSlice('\n')
				}
				if e == io.EOF {
					warn("partial_file")
				}
				if e == io.EOF {
					return
				}
				continue
			}
			line = rest
		}
		if e == io.EOF {
			if len(line) > 0 {
				warn("partial_file")
			}
			return
		}
		if e != nil {
			warn("source_failure")
			return
		}
		if len(line) > maxLine {
			warn("oversized_line")
			continue
		}
		consume(line)
	}
}
func add(x Observation, h Home, source string, c *Coverage, r *Result, seen map[string]Observation, gen map[string][]string, warn func(string, string), asOf time.Time) {
	if x.Time.IsZero() {
		c.Rejected++
		warn("missing_identity_or_usage", h.Label+"/"+x.Agent)
		return
	}
	if !asOf.IsZero() && x.Time.After(asOf) {
		return
	}
	x.Grain = "request"
	x.SourceKind = x.Agent + "_session"
	if x.Agent == "copilot" {
		x.Grain = "model_segment"
	}
	if x.Agent == "pi" && (strings.Contains(source, "subagent-artifacts/") || strings.Contains(source, "subagents/artifacts/")) {
		x.SourceKind = "pi_subagent_artifact"
	}
	x.Repo = h.Repo
	x.Home = h.Label
	x.Source = source
	key := x.Agent + "/" + x.Provider + "/" + x.ID
	x.IdentityKey = hashKey(key)
	x.Disposition = "included"
	if strings.HasPrefix(x.ID, "gen_") && !(x.Agent == "claude" && seen[key].ID != "") {
		for _, other := range gen[x.ID] {
			prev := seen[other]
			if prev.Model == x.Model && prev.Provider == x.Provider && abs(prev.Time.Sub(x.Time)) <= time.Minute {
				key = other
				break
			}
			markRequestConflict(r, x, prev)
			r.Conflicts++
			warn("identity_conflict", x.Agent)
		}
		gen[x.ID] = append(gen[x.ID], key)
	}
	if old, ok := seen[key]; ok && (old.Model != x.Model || old.Provider != x.Provider || x.Agent != "claude" && abs(old.Time.Sub(x.Time)) > time.Minute) {
		markRequestConflict(r, x, old)
		key += "/" + source
		x.ID += "/" + hashKey(source)
		if !strings.HasPrefix(x.ID, "gen_") {
			r.Conflicts++
			warn("identity_conflict", x.Agent)
		}
	}
	if old, ok := seen[key]; ok {
		if x.Agent != "claude" && tokenConflict(x.Tokens, old.Tokens) {
			markRequestConflict(r, x, old)
			r.Conflicts++
			warn("identity_conflict", x.Agent)
			x.ID += "/" + hashKey(source)
			seen[key+"/"+source] = x
			return
		}
		if reconcileRequestedDuplicates(&x, &old) {
			r.Conflicts++
			warn("requested_settings_conflict", x.Agent)
		}
		seen[key] = old
		r.Duplicates++
		if better(x, old) {
			seen[key] = x
		}
		return
	}
	seen[key] = x
	c.Units++
	t := x.Time
	if c.First == nil || t.Before(*c.First) {
		c.First = &t
	}
	if c.Last == nil || t.After(*c.Last) {
		c.Last = &t
	}
}
func abs(d time.Duration) time.Duration {
	if d < 0 {
		return -d
	}
	return d
}
func better(a, b Observation) bool {
	count := func(t Tokens) int {
		n := 0
		for _, v := range []Token{t.Input, t.Output, t.CacheRead, t.CacheWrite, t.Reasoning} {
			if v.Value != nil {
				n++
			}
		}
		return n
	}
	if a.Session != "" && b.Session == "" {
		return true
	}
	if a.Session == "" && b.Session != "" {
		return false
	}
	if count(a.Tokens) != count(b.Tokens) {
		return count(a.Tokens) > count(b.Tokens)
	}
	if a.Agent == "claude" && a.Tokens.Output.Value != nil && b.Tokens.Output.Value != nil && *a.Tokens.Output.Value != *b.Tokens.Output.Value {
		return *a.Tokens.Output.Value > *b.Tokens.Output.Value
	}
	if (a.Performance != nil) != (b.Performance != nil) {
		return a.Performance != nil
	}
	return a.Source < b.Source
}

func tokenConflict(a, b Tokens) bool {
	for i, x := range []Token{a.Input, a.Output, a.CacheRead, a.CacheWrite, a.Reasoning, a.Total} {
		y := []Token{b.Input, b.Output, b.CacheRead, b.CacheWrite, b.Reasoning, b.Total}[i]
		if x.Value != nil && y.Value != nil && *x.Value != *y.Value {
			return true
		}
	}
	return false
}

// Only declared worktree containers are inspected; repository contents are never searched.
func worktreeHomes(repo, label string) []Home {
	out := []Home{}
	for _, rel := range []string{".pi/worktrees", ".claude/worktrees", ".yolo/durable/worktrees"} {
		root := filepath.Join(repo, rel)
		st, e := os.Lstat(root)
		if os.IsNotExist(e) {
			continue
		}
		if e != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
			out = append(out, Home{Repo: label, Label: label + "/" + rel, Issue: "discovery_failure"})
			continue
		}
		dirs, e := os.ReadDir(root)
		if e != nil {
			out = append(out, Home{Repo: label, Label: label + "/" + rel, Issue: "discovery_failure"})
			continue
		}
		if len(dirs) > 512 {
			out = append(out, Home{Repo: label, Label: label + "/" + rel, Issue: "discovery_bound"})
			dirs = dirs[:512]
		}
		for _, d := range dirs {
			if !d.IsDir() || d.Type()&os.ModeSymlink != 0 {
				continue
			}
			paths := []string{filepath.Join(root, d.Name())}
			if d.Name() == "pi-subagents" {
				entries, e := os.ReadDir(paths[0])
				if e == nil {
					if len(entries) > 512 {
						entries = entries[:512]
						out = append(out, Home{Repo: label, Label: label + "/" + rel, Issue: "discovery_bound"})
					}
					for _, entry := range entries {
						if entry.IsDir() && entry.Type()&os.ModeSymlink == 0 {
							paths = append(paths, filepath.Join(paths[0], entry.Name()))
						}
					}
				}
			}
			for _, p := range paths {
				for _, store := range []string{".pi", ".yolo/home", ".yolo/unified-home"} {
					candidate := filepath.Join(p, store)
					if st, e := os.Lstat(candidate); e == nil && st.IsDir() && st.Mode()&os.ModeSymlink == 0 {
						out = append(out, Home{Path: candidate, Repo: label, Label: label + "/worktree/" + d.Name() + "/" + store})
					}
				}
			}
		}
	}
	return out
}

func markRequestConflict(r *Result, views ...Observation) {
	if r.conflictedIdentities == nil {
		r.conflictedIdentities = map[string]bool{}
	}
	for _, x := range views {
		r.conflictedIdentities[x.IdentityKey] = true
	}
}
