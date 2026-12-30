package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
)

func sourceHomes(roots homes, noDefaults bool, repo string) []local.Home {
	hs := []local.Home{}
	if includeDefaultHomes(roots, noDefaults) {
		hs = local.DefaultHomes()
	}
	for i, p := range roots {
		hs = append(hs, local.Home{Path: p, Repo: "LOCAL", Label: fmt.Sprintf("explicit/%d", i+1), Explicit: true})
	}
	repos := splitCSV(repo)
	selected := []local.Home{}
	for _, h := range hs {
		// Issue-only entries carry no repo and exist to report a missing
		// configured root; keep them through repo filtering so a bad root
		// stays visible.
		if h.Issue != "" || len(repos) == 0 || matchRepo(h.Repo, repos) {
			selected = append(selected, h)
		}
	}
	return selected
}

func matchRepo(homeRepo string, repos []string) bool {
	base := filepath.Base(homeRepo)
	for _, r := range repos {
		if homeRepo == r || base == r {
			return true
		}
	}
	return false
}

func opaqueKey(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))[:24]
}

func runRequests(args []string, out, diag io.Writer, sources bool) int {
	fs := flag.NewFlagSet("requests", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var performanceDirs homes
	fs.Var(&performanceDirs, "performance-dir", "existing absolute private core performance directory (repeatable; overrides PI_API_PERFORMANCE_DIR)")
	performanceRepo := fs.String("performance-repo", "", "caller-assigned scope label for performance directories; not observed request origin")
	var roots homes
	fs.Var(&roots, "home", "agent home (repeatable; overrides defaults)")
	noDefaults := fs.Bool("no-default-homes", false, "skip defaults")
	repo := fs.String("repo", "", "exact repo label or basename, e.g. example-repo")
	agent := fs.String("agent", "pi", "agent: pi, claude, claude-projects, codex, copilot, gemini, all")
	since := fs.String("since", "", "inclusive RFC3339 lower time bound (requests default: last 24 hours)")
	until := fs.String("as-of", "", "inclusive RFC3339 upper time bound")
	cache := fs.String("cache-dir", "", "private accounting cache")
	full := fs.Bool("revalidate", false, "reparse every file")
	limit := fs.Int("limit", 100, "newest rows per grain (0 returns all)")
	if fs.Parse(args) != nil || fs.NArg() != 0 || *limit < 0 {
		fmt.Fprintln(diag, "invalid flags")
		return 1
	}
	valid := map[string]bool{"pi": true, "claude": true, "claude-projects": true, "codex": true, "copilot": true, "gemini": true, "all": true}
	if !valid[*agent] {
		fmt.Fprintln(diag, "invalid agent")
		return 1
	}
	now := time.Now().UTC()
	if *until != "" {
		var err error
		now, err = time.Parse(time.RFC3339Nano, *until)
		if err != nil {
			fmt.Fprintln(diag, "invalid as-of")
			return 1
		}
	}
	start := now.Add(-24 * time.Hour)
	if *since != "" {
		var err error
		start, err = time.Parse(time.RFC3339Nano, *since)
		if err != nil {
			fmt.Fprintln(diag, "invalid since")
			return 1
		}
	}
	if start.After(now) {
		fmt.Fprintln(diag, "since is after as-of")
		return 1
	}
	filter := *agent
	if filter == "all" {
		filter = ""
	}
	hs := sourceHomes(roots, *noDefaults, *repo)
	if sources {
		type source struct {
			Repo        string   `json:"repo"`
			Home        string   `json:"source_key"`
			StoreKinds  []string `json:"store_kinds"`
			Transport   string   `json:"transport_scope"`
			Status      string   `json:"status"`
			Attribution string   `json:"repo_attribution"`
		}
		rows := []source{}
		for _, h := range hs {
			if st, err := os.Lstat(h.Path); err == nil && st.IsDir() && st.Mode()&os.ModeSymlink == 0 {
				rows = append(rows, source{h.Repo, opaqueKey(h.Path), []string{"transcript", "committed_workflow_sdk_and_aggregate"}, "uncollected_opt_in_core_attempts", "available", "recognized_home_scope"})
			}
		}
		failedCore := false
		for _, s := range local.DiscoverCore(local.Options{PerformanceDirs: selectedPerformanceDirs(performanceDirs), PerformanceRepo: *performanceRepo, Repo: *repo, Homes: hs, Agent: filter}) {
			rows = append(rows, source{s.Repo, s.Key, []string{s.Kind}, "standalone_core_terminal_evidence", s.Status, s.Attribution})
			if s.Status != "available" {
				failedCore = true
			}
		}
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		if enc.Encode(rows) != nil {
			return 1
		}
		if len(rows) == 0 || failedCore {
			return 2
		}
		return 0
	}
	r := local.Scan(local.Options{PerformanceDirs: selectedPerformanceDirs(performanceDirs), PerformanceRepo: *performanceRepo, Repo: *repo, CacheDir: *cache, Revalidate: *full, Homes: hs, NoDefaults: true, Agent: filter, Since: start, AsOf: now})
	type request struct {
		local.Observation
		SessionKey string `json:"session_key,omitempty"`
		RequestKey string `json:"request_key"`
	}
	rows := []request{}
	for i := len(r.Observations) - 1; i >= 0 && (*limit == 0 || len(rows) < *limit); i-- {
		x := r.Observations[i]
		key := ""
		if x.Session != "" {
			key = local.SessionKey(x.Session)
		}
		rows = append(rows, request{x, key, opaqueKey(x.Agent, x.Provider, x.ID)})
	}
	sdk := r.SDKObservations
	sdkLimited := *limit > 0 && len(sdk) > *limit
	if sdkLimited {
		sdk = sdk[len(sdk)-*limit:]
	}
	payload := struct {
		local.CoreEvidence
		PiTransport []local.PiTransportCoverage `json:"pi_transport_coverage"`

		SDK        []local.SDKObservation `json:"sdk_observations"`
		Evidence   local.EvidenceCoverage `json:"evidence_coverage"`
		SDKLimited bool                   `json:"sdk_limited"`
		Schema     int                    `json:"schema"`
		Since      time.Time              `json:"since"`
		AsOf       time.Time              `json:"as_of"`
		Matched    int                    `json:"matched"`
		Limited    bool                   `json:"limited"`
		Requests   []request              `json:"requests"`
		Coverage   []local.Coverage       `json:"coverage"`
		Warnings   []local.Warning        `json:"warnings"`
	}{r.CoreEvidence.Capped(*limit), local.SummarizePiTransport(r, hs), sdk, r.Evidence, sdkLimited, 2, start, now, len(r.Observations), len(r.Observations) > len(rows), rows, r.Coverage, r.Warnings}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	if enc.Encode(payload) != nil {
		return 1
	}
	if len(rows)+len(sdk)+r.MatchedAttempts+r.MatchedGaps == 0 {
		return 2
	}
	for _, w := range r.Warnings {
		if w.Code != "missing_default_root" {
			return 2
		}
	}
	return 0
}

func parseWindow(since, asof string) (time.Time, time.Time, error) {
	var a, b time.Time
	var err error
	if since != "" {
		a, err = time.Parse(time.RFC3339Nano, since)
		if err != nil {
			return a, b, err
		}
	}
	if asof != "" {
		b, err = time.Parse(time.RFC3339Nano, asof)
		if err != nil {
			return a, b, err
		}
	}
	if !b.IsZero() && a.After(b) {
		return a, b, fmt.Errorf("inverted window")
	}
	return a.UTC(), b.UTC(), nil
}
