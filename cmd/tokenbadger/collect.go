package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"github.com/mschulkind-oss/tokenbadger/internal/derive"
	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"io"
	"time"
)

// collect deliberately does not filter cumulative agents into request time windows.
func runCollect(args []string, out, diag io.Writer) int {
	fs := flag.NewFlagSet("collect", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var receipts homes
	fs.Var(&receipts, "seatbench-receipt", "absolute Seatbench receipt.json path (repeatable; fallback invocation evidence only)")
	var performanceDirs homes
	fs.Var(&performanceDirs, "performance-dir", "existing absolute private core performance directory (repeatable; overrides PI_API_PERFORMANCE_DIR)")
	performanceRepo := fs.String("performance-repo", "", "caller-assigned scope label for performance directories; not observed request origin")
	var roots homes
	fs.Var(&roots, "home", "explicit home (repeatable)")
	no := fs.Bool("no-default-homes", false, "skip defaults")
	repo := fs.String("repo", "", "repo basename or label")
	agent := fs.String("agent", "all", "supported agent or all")
	cache := fs.String("cache-dir", "", "private normalized accounting cache")
	limit := fs.Int("limit", 0, "newest request rows (0 returns all); summaries always cover all requests")
	since := fs.String("since", "", "inclusive request invocation start UTC")
	asof := fs.String("as-of", "", "inclusive request invocation start UTC")
	full := fs.Bool("revalidate", false, "reparse every file")
	if fs.Parse(args) != nil || fs.NArg() != 0 || *limit < 0 {
		fmt.Fprintln(diag, "invalid flags")
		return 1
	}
	if len(receipts) > local.MaxSeatbenchReceipts {
		fmt.Fprintf(diag, "at most %d Seatbench receipts allowed\n", local.MaxSeatbenchReceipts)
		return 1
	}
	if len(receipts) > 0 && (*repo != "" || *agent != "all") {
		fmt.Fprintln(diag, "--seatbench-receipt requires --agent all and no --repo")
		return 1
	}
	valid := map[string]bool{"all": true, "pi": true, "claude": true, "claude-projects": true, "codex": true, "copilot": true, "gemini": true}
	if !valid[*agent] {
		return 1
	}
	filter := *agent
	if filter == "all" {
		filter = ""
	}
	now := time.Now().UTC()
	start, end, err := parseWindow(*since, *asof)
	if err != nil {
		fmt.Fprintln(diag, "invalid time window")
		return 1
	}
	hs := sourceHomes(roots, *no, *repo)
	r := local.Scan(local.Options{PerformanceDirs: selectedPerformanceDirs(performanceDirs), PerformanceRepo: *performanceRepo, Repo: *repo, Since: start, AsOf: end, Homes: hs, NoDefaults: true, Agent: filter, CacheDir: *cache, Revalidate: *full})
	type request struct {
		local.Observation
		RequestKey string `json:"request_key"`
		SessionKey string `json:"session_key,omitempty"`
	}
	requests := []request{}
	for i := len(r.Observations) - 1; i >= 0 && (*limit == 0 || len(requests) < *limit); i-- {
		x := r.Observations[i]
		session := ""
		if x.Session != "" {
			session = local.SessionKey(x.Session)
		}
		requests = append(requests, request{x, opaqueKey(x.Agent, x.Provider, x.ID), session})
	}
	sdk := r.SDKObservations
	sdkLimited := *limit > 0 && len(sdk) > *limit
	if sdkLimited {
		sdk = sdk[len(sdk)-*limit:]
	}
	seatbench, receiptWarnings := local.ReadSeatbenchReceipts(receipts, start, end, *limit)
	payload := struct {
		*local.SeatbenchEvidence
		local.CoreEvidence
		PiTransport []local.PiTransportCoverage `json:"pi_transport_coverage"`

		Readiness      derive.Readiness           `json:"comparison_readiness"`
		SDKSummaries   []derive.SDKRequestSummary `json:"sdk_request_summaries"`
		SDK            []local.SDKObservation     `json:"sdk_observations"`
		Evidence       local.EvidenceCoverage     `json:"evidence_coverage"`
		SDKLimited     bool                       `json:"sdk_limited"`
		Since          time.Time                  `json:"since"`
		AsOf           time.Time                  `json:"as_of"`
		Matched        int                        `json:"matched_local_units"`
		Limited        bool                       `json:"limited"`
		Summaries      []derive.Summary           `json:"request_summaries"`
		Schema         int                        `json:"schema"`
		CollectedAt    time.Time                  `json:"collected_at"`
		Collection     local.Collection           `json:"collection"`
		Requests       []request                  `json:"requests"`
		WorkflowAgents []local.WorkflowAgent      `json:"workflow_agents"`
		Coverage       []local.Coverage           `json:"coverage"`
		Warnings       []local.Warning            `json:"warnings"`
		Duplicates     int                        `json:"duplicates"`
		Conflicts      int                        `json:"conflicts"`
	}{seatbench, r.CoreEvidence.Capped(*limit), local.SummarizePiTransport(r, hs), derive.CaptureReadiness(r), derive.SummarizeSDK(r.SDKObservations), sdk, r.Evidence, sdkLimited, start, end, len(r.Observations), len(requests) < len(r.Observations), derive.Summarize(r.Observations), 3, now, r.Collection, requests, r.WorkflowAgents, r.Coverage, append(r.Warnings, receiptWarnings...), r.Duplicates, r.Conflicts}
	elapsed := time.Since(now).Milliseconds()
	payload.Collection.ElapsedMS = &elapsed
	payload.Collection.VerifiedAt = now
	e := json.NewEncoder(out)
	if e.Encode(payload) != nil {
		return 1
	}
	for _, w := range payload.Warnings {
		if w.Code != "missing_default_root" {
			return 2
		}
	}
	if len(requests)+len(r.WorkflowAgents)+len(sdk)+r.MatchedAttempts+r.MatchedGaps == 0 && (seatbench == nil || seatbench.Matched == 0) {
		return 2
	}
	return 0
}
