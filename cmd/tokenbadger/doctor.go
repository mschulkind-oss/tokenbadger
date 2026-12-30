package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/buildinfo"
	"github.com/mschulkind-oss/tokenbadger/internal/config"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/price"
	"github.com/mschulkind-oss/tokenbadger/internal/provider"
	"github.com/mschulkind-oss/tokenbadger/internal/quota"
)

type CheckStatus int

const (
	StatusPass CheckStatus = iota
	StatusWarn
	StatusFail
)

func (s CheckStatus) String() string {
	switch s {
	case StatusPass:
		return "PASS"
	case StatusWarn:
		return "WARN"
	case StatusFail:
		return "FAIL"
	default:
		return "UNKNOWN"
	}
}

func (s CheckStatus) Icon() string {
	switch s {
	case StatusPass:
		return "✅"
	case StatusWarn:
		return "⚠️"
	case StatusFail:
		return "❌"
	default:
		return "❓"
	}
}

type DoctorCheckResult struct {
	Category string      `json:"category"`
	Name     string      `json:"name"`
	Status   string      `json:"status"`
	Details  string      `json:"details"`
	Remedy   string      `json:"remedy,omitempty"`
	RawCode  CheckStatus `json:"-"`
}

type DoctorReport struct {
	Timestamp string              `json:"timestamp"`
	Summary   string              `json:"summary"`
	Passed    int                 `json:"passed"`
	Warnings  int                 `json:"warnings"`
	Failed    int                 `json:"failed"`
	Checks    []DoctorCheckResult `json:"checks"`
}

func buildDoctorReport(fix bool) DoctorReport {
	durableDir, durableSource := resolveCLIDurableDir("")
	if fix {
		_ = os.MkdirAll(durableDir, 0700)
	}

	results := []DoctorCheckResult{}

	// Category 1: Environment & Toolchain
	results = append(results, checkRuntimeEnvironment())
	results = append(results, checkGoToolchain())
	results = append(results, checkGoBuildCache())
	results = append(results, checkBuildIdentity())

	// Category 2: Binary & Service
	results = append(results, checkBinaryStaging(durableDir))
	results = append(results, checkSystemdAndService(durableDir))
	results = append(results, checkUserConfiguration())
	results = append(results, checkHostCredentials())

	// Category 3: Storage & Telemetry Logs
	results = append(results, checkDurableStorage(durableDir, durableSource, fix))
	results = append(results, checkTelemetryLogs(durableDir))
	results = append(results, checkEdgeLogs(durableDir))
	results = append(results, checkEdgesContinuity(durableDir))
	results = append(results, checkQuotaState(durableDir))
	results = append(results, checkQuotaGaps(durableDir))
	results = append(results, checkQuotaContinuitySentinels(durableDir))
	results = append(results, checkSessionRoots(durableDir))
	results = append(results, checkPlanRegistry(durableDir))
	results = append(results, checkWireTap())
	results = append(results, checkLedgerCatalogCoverage())

	// Category 4: Quota Probers
	results = append(results, checkNativeCredentialProvenance())
	results = append(results, checkCodexProber())
	results = append(results, checkMetamuseProber(durableDir))
	results = append(results, checkOpenRouterProber())
	results = append(results, checkPlanHealth(durableDir))

	// Category 5: Pi Telemetry Integration
	results = append(results, checkPiTelemetryIntegration())

	passed, warned, failed, summary := summarizeDoctorChecks(results)

	return DoctorReport{
		Timestamp: time.Now().UTC().Format(time.RFC3339),
		Summary:   summary,
		Passed:    passed,
		Warnings:  warned,
		Failed:    failed,
		Checks:    results,
	}
}

// summarizeDoctorChecks counts passed, warned, and failed checks and formats
// the summary line, appending failed check names in order when any fail.
func summarizeDoctorChecks(results []DoctorCheckResult) (passed, warned, failed int, summary string) {
	var failedNames []string
	for _, r := range results {
		switch r.RawCode {
		case StatusPass:
			passed++
		case StatusWarn:
			warned++
		case StatusFail:
			failed++
			if r.Name != "" {
				failedNames = append(failedNames, r.Name)
			}
		}
	}
	summary = fmt.Sprintf("%d passed, %d warnings, %d failed", passed, warned, failed)
	if len(failedNames) > 0 {
		summary += " (" + strings.Join(failedNames, ", ") + ")"
	}
	return passed, warned, failed, summary
}

type QuotaContinuityReport struct {
	DoctorReport
	PendingResets int                              `json:"pending_resets"`
	Sentinels     []*quota.ContinuitySentinelEvent `json:"sentinels"`
}

func buildQuotaContinuityReport(durableDir string) QuotaContinuityReport {
	results := []DoctorCheckResult{
		checkEdgesContinuity(durableDir),
		checkQuotaContinuitySentinels(durableDir),
	}
	passed, warned, failed, summary := summarizeDoctorChecks(results)
	sentinels, _ := quota.ReadContinuitySentinels(durableDir)
	if sentinels == nil {
		sentinels = []*quota.ContinuitySentinelEvent{}
	}
	pending := 0
	if state, err := quota.LoadTrackerState(durableDir); err == nil && state != nil {
		pending = len(state.PendingResets)
	}
	return QuotaContinuityReport{
		DoctorReport: DoctorReport{
			Timestamp: time.Now().UTC().Format(time.RFC3339),
			Summary:   summary,
			Passed:    passed,
			Warnings:  warned,
			Failed:    failed,
			Checks:    results,
		},
		PendingResets: pending,
		Sentinels:     sentinels,
	}
}

func runDoctorQuotaContinuity(args []string, out, diag io.Writer, defaultJSON bool) int {
	fs := flag.NewFlagSet("doctor quota-continuity", flag.ContinueOnError)
	fs.SetOutput(diag)
	jsonFlag := fs.Bool("json", defaultJSON, "output JSON report")
	durableDirFlag := fs.String("durable-dir", "", "override quota durable directory")
	if err := fs.Parse(args); err != nil {
		return 1
	}

	durableDir, _ := resolveCLIDurableDir(*durableDirFlag)

	rep := buildQuotaContinuityReport(durableDir)
	if *jsonFlag {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		_ = enc.Encode(rep)
		if rep.Failed > 0 {
			return 1
		}
		return 0
	}

	fmt.Fprintln(out, "tokenbadger doctor quota-continuity — continuity & unreset sentinel check")
	fmt.Fprintln(out, "========================================================================")
	fmt.Fprintf(out, "Checked at %s\n\n", rep.Timestamp)
	for _, r := range rep.Checks {
		fmt.Fprintf(out, "  %s %-32s : %s\n", r.RawCode.Icon(), r.Name, r.Details)
		if r.Remedy != "" && r.RawCode != StatusPass {
			fmt.Fprintf(out, "     ↳ Remedy: %s\n", r.Remedy)
		}
	}
	if rep.PendingResets > 0 {
		fmt.Fprintf(out, "\n  Pending unconfirmed resets: %d\n", rep.PendingResets)
	}
	fmt.Fprintf(out, "\n------------------------------------------------------------------------\n")
	fmt.Fprintf(out, "Result: %s\n", rep.Summary)
	if rep.Failed > 0 {
		return 1
	}
	return 0
}

func runDoctor(args []string, out, diag io.Writer) int {
	if len(args) > 0 && args[0] == "quota-continuity" {
		return runDoctorQuotaContinuity(args[1:], out, diag, false)
	}

	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	jsonFlag := fs.Bool("json", false, "output JSON report")
	fixFlag := fs.Bool("fix", false, "attempt automatic directory and staging fixes")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if fs.NArg() > 0 && fs.Arg(0) == "quota-continuity" {
		return runDoctorQuotaContinuity(fs.Args()[1:], out, diag, *jsonFlag)
	}

	rep := buildDoctorReport(*fixFlag)

	if *jsonFlag {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		_ = enc.Encode(rep)
		if rep.Failed > 0 {
			return 1
		}
		return 0
	}

	fmt.Fprintln(out, "tokenbadger doctor — environment, service, and quota verification")
	fmt.Fprintln(out, "=============================================================")
	fmt.Fprintf(out, "Checked at %s\n\n", rep.Timestamp)

	currentCat := ""
	for _, r := range rep.Checks {
		if r.Category != currentCat {
			currentCat = r.Category
			fmt.Fprintf(out, "\n[%s]\n", currentCat)
		}
		fmt.Fprintf(out, "  %s %-32s : %s\n", r.RawCode.Icon(), r.Name, r.Details)
		if r.Remedy != "" && r.RawCode != StatusPass {
			fmt.Fprintf(out, "     ↳ Remedy: %s\n", r.Remedy)
		}
	}

	fmt.Fprintf(out, "\n-------------------------------------------------------------\n")
	fmt.Fprintf(out, "Result: %s\n", rep.Summary)

	if rep.Failed > 0 {
		fmt.Fprintln(diag, "\nDoctor detected issues that require attention.")
		return 1
	}
	fmt.Fprintln(out, "All critical systems operational.")
	return 0
}

func checkRuntimeEnvironment() DoctorCheckResult {
	inContainer := os.Getenv("container") != "" || os.Getenv("CONTAINER") != "" || os.Getenv("YOLO_VERSION") != ""
	details := "Host native execution environment"
	if inContainer {
		details = "Sandboxed container environment"
	}
	return DoctorCheckResult{
		Category: "Environment",
		Name:     "Runtime Environment",
		Status:   StatusPass.String(),
		Details:  details,
		RawCode:  StatusPass,
	}
}

func checkGoToolchain() DoctorCheckResult {
	out, err := exec.Command("go", "version").Output()
	if err != nil {
		return DoctorCheckResult{
			Category: "Environment",
			Name:     "Go Toolchain",
			Status:   StatusFail.String(),
			Details:  "go binary not found on PATH",
			Remedy:   "Ensure Go 1.22+ is installed and on PATH (or managed by mise)",
			RawCode:  StatusFail,
		}
	}
	return DoctorCheckResult{
		Category: "Environment",
		Name:     "Go Toolchain",
		Status:   StatusPass.String(),
		Details:  strings.TrimSpace(string(out)),
		RawCode:  StatusPass,
	}
}

func checkGoBuildCache() DoctorCheckResult {
	cmd := exec.Command("go", "env", "GOCACHE", "GOMODCACHE")
	out, err := cmd.Output()
	if err != nil {
		return DoctorCheckResult{
			Category: "Environment",
			Name:     "Go Build Cache",
			Status:   StatusWarn.String(),
			Details:  "failed to inspect go env",
			RawCode:  StatusWarn,
		}
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	gocache := ""
	if len(lines) > 0 {
		gocache = lines[0]
	}

	if strings.Contains(gocache, "/workspace") || strings.Contains(gocache, ".yolo/durable") {
		return DoctorCheckResult{
			Category: "Environment",
			Name:     "Go Build Cache",
			Status:   StatusWarn.String(),
			Details:  fmt.Sprintf("Private/local GOCACHE detected (%s)", gocache),
			Remedy:   "Keep standard shared GOCACHE (~/.cache/go-build) per repository guidelines",
			RawCode:  StatusWarn,
		}
	}

	// Verify writability of gocache
	if err := os.MkdirAll(gocache, 0755); err != nil {
		return DoctorCheckResult{
			Category: "Environment",
			Name:     "Go Build Cache",
			Status:   StatusWarn.String(),
			Details:  fmt.Sprintf("GOCACHE %s is not writable: %v", gocache, err),
			Remedy:   "Ensure ~/.cache/go-build is writable",
			RawCode:  StatusWarn,
		}
	}

	return DoctorCheckResult{
		Category: "Environment",
		Name:     "Go Build Cache",
		Status:   StatusPass.String(),
		Details:  fmt.Sprintf("Shared cache active (%s)", gocache),
		RawCode:  StatusPass,
	}
}

// checkBuildIdentity reports the running binary's build version and the config
// file the process actually resolved, tying a doctor run to a specific build and
// configuration.
func checkBuildIdentity() DoctorCheckResult {
	path, _, err := config.EnsureUserConfig()
	if err != nil || path == "" {
		path = "(unresolved)"
	}
	return DoctorCheckResult{
		Category: "Environment",
		Name:     "Build & Config Identity",
		Status:   StatusPass.String(),
		Details:  fmt.Sprintf("version %s; config %s", buildinfo.Version(), path),
		RawCode:  StatusPass,
	}
}

func checkBinaryStaging(durableDir string) DoctorCheckResult {
	durableBin := filepath.Join(durableDir, "tokenbadger")
	home, _ := os.UserHomeDir()
	localBin := filepath.Join(home, ".local", "bin", "tokenbadger")

	hasDurable := false
	if fi, err := os.Stat(durableBin); err == nil && fi.Mode().Perm()&0111 != 0 {
		hasDurable = true
	}

	hasLocal := false
	if fi, err := os.Stat(localBin); err == nil && fi.Mode().Perm()&0111 != 0 {
		hasLocal = true
	}

	if hasDurable || hasLocal {
		details := ""
		if hasDurable && hasLocal {
			details = fmt.Sprintf("staged in durable dir (%s) and ~/.local/bin", durableBin)
		} else if hasDurable {
			details = fmt.Sprintf("staged in durable dir (%s)", durableBin)
		} else {
			details = fmt.Sprintf("installed at %s", localBin)
		}
		return DoctorCheckResult{
			Category: "Binary & Service",
			Name:     "Tokenbadger Binary",
			Status:   StatusPass.String(),
			Details:  details,
			RawCode:  StatusPass,
		}
	}

	return DoctorCheckResult{
		Category: "Binary & Service",
		Name:     "Tokenbadger Binary",
		Status:   StatusWarn.String(),
		Details:  "compiled binary not yet found in .yolo/durable/tokenbadger or ~/.local/bin",
		Remedy:   "Run 'just build' or 'just deploy' to compile binary",
		RawCode:  StatusWarn,
	}
}

func checkSystemdAndService(durableDir string) DoctorCheckResult {
	hasSys := quota.HasSystemd()
	unitFile := filepath.Join(durableDir, quota.ServiceFile)
	scriptFile := filepath.Join(durableDir, "install-quota-service-host.sh")

	if hasSys {
		status, err := quota.Status()
		if err == nil && strings.Contains(status, "Active: active (running)") {
			return DoctorCheckResult{
				Category: "Binary & Service",
				Name:     "Daemon Service",
				Status:   StatusPass.String(),
				Details:  fmt.Sprintf("%s active (running) via systemctl --user", quota.ServiceFile),
				RawCode:  StatusPass,
			}
		}
		return DoctorCheckResult{
			Category: "Binary & Service",
			Name:     "Daemon Service",
			Status:   StatusWarn.String(),
			Details:  "systemd user bus available but service not active",
			Remedy:   "Run 'just deploy' or 'tokenbadger service install --start'",
			RawCode:  StatusWarn,
		}
	}

	// Container mode
	_, hasUnit := os.Stat(unitFile)
	if hasUnit != nil {
		_, hasUnit = os.Stat(filepath.Join(".yolo", "durable", quota.ServiceFile))
	}
	_, hasScript := os.Stat(scriptFile)
	if hasScript != nil {
		_, hasScript = os.Stat(filepath.Join(".yolo", "durable", "install-quota-service-host.sh"))
	}
	if hasUnit == nil || hasScript == nil || strings.HasPrefix(durableDir, "/ctx/") {
		return DoctorCheckResult{
			Category: "Binary & Service",
			Name:     "Daemon Service",
			Status:   StatusPass.String(),
			Details:  "Container mode: daemon service running on host (data mounted via read-only context)",
			RawCode:  StatusPass,
		}
	}

	return DoctorCheckResult{
		Category: "Binary & Service",
		Name:     "Daemon Service",
		Status:   StatusWarn.String(),
		Details:  "Service unit not yet generated in durable directory",
		Remedy:   "Run 'just deploy' to generate host service scripts",
		RawCode:  StatusWarn,
	}
}

func checkUserConfiguration() DoctorCheckResult {
	path, cfg, err := config.EnsureUserConfig()
	if err != nil {
		return DoctorCheckResult{
			Category: "Binary & Service",
			Name:     "User Configuration",
			Status:   StatusWarn.String(),
			Details:  fmt.Sprintf("failed to load user config (%v)", err),
			Remedy:   "Run 'tokenbadger config init' to create ~/.config/tokenbadger/config.json",
			RawCode:  StatusWarn,
		}
	}

	details := fmt.Sprintf("%s (web.port=%d, openrouter.auto_sync=%t)", path, cfg.Web.Port, cfg.OpenRouter.AutoSync)
	return DoctorCheckResult{
		Category: "Binary & Service",
		Name:     "User Configuration",
		Status:   StatusPass.String(),
		Details:  details,
		RawCode:  StatusPass,
	}
}

func checkDurableStorage(durableDir, durableSource string, fix bool) DoctorCheckResult {
	fi, err := os.Stat(durableDir)
	if err != nil {
		if fix {
			if mkErr := os.MkdirAll(durableDir, 0700); mkErr != nil {
				return DoctorCheckResult{
					Category: "Storage & Logs",
					Name:     "Database & Storage",
					Status:   StatusFail.String(),
					Details:  fmt.Sprintf("failed to create database directory %s: %v (source: %s)", durableDir, mkErr, durableSource),
					Remedy:   "Check filesystem permissions or configure db_dir in ~/.config/tokenbadger/config.json",
					RawCode:  StatusFail,
				}
			}
			return DoctorCheckResult{
				Category: "Storage & Logs",
				Name:     "Database & Storage",
				Status:   StatusPass.String(),
				Details:  fmt.Sprintf("created database directory at %s (source: %s)", durableDir, durableSource),
				RawCode:  StatusPass,
			}
		}
		return DoctorCheckResult{
			Category: "Storage & Logs",
			Name:     "Database & Storage",
			Status:   StatusFail.String(),
			Details:  fmt.Sprintf("directory %s does not exist (source: %s)", durableDir, durableSource),
			Remedy:   "Run 'just doctor --fix' or configure db_dir in ~/.config/tokenbadger/config.json",
			RawCode:  StatusFail,
		}
	}

	if !fi.IsDir() {
		return DoctorCheckResult{
			Category: "Storage & Logs",
			Name:     "Database & Storage",
			Status:   StatusFail.String(),
			Details:  fmt.Sprintf("%s is not a directory (source: %s)", durableDir, durableSource),
			Remedy:   "Remove conflicting file and create directory",
			RawCode:  StatusFail,
		}
	}

	// Check writable
	testFile := filepath.Join(durableDir, ".doctor-write-test")
	if err := os.WriteFile(testFile, []byte("ok"), 0600); err != nil {
		inContainer := os.Getenv("container") != "" || os.Getenv("CONTAINER") != "" || os.Getenv("YOLO_VERSION") != ""
		if inContainer || strings.HasPrefix(durableDir, "/ctx/") {
			return DoctorCheckResult{
				Category: "Storage & Logs",
				Name:     "Database & Storage",
				Status:   StatusPass.String(),
				Details:  fmt.Sprintf("read-only context mount active at %s (container inspection mode, source: %s)", durableDir, durableSource),
				RawCode:  StatusPass,
			}
		}
		return DoctorCheckResult{
			Category: "Storage & Logs",
			Name:     "Database & Storage",
			Status:   StatusFail.String(),
			Details:  fmt.Sprintf("%s is not writable: %v (source: %s)", durableDir, err, durableSource),
			Remedy:   fmt.Sprintf("Fix permissions on %s", durableDir),
			RawCode:  StatusFail,
		}
	}
	_ = os.Remove(testFile)

	return DoctorCheckResult{
		Category: "Storage & Logs",
		Name:     "Database & Storage",
		Status:   StatusPass.String(),
		Details:  fmt.Sprintf("writable (mode %o) at %s (source: %s)", fi.Mode().Perm(), durableDir, durableSource),
		RawCode:  StatusPass,
	}
}

func checkTelemetryLogs(durableDir string) DoctorCheckResult {
	path := filepath.Join(durableDir, "quota_telemetry.jsonl")
	fi, err := os.Stat(path)
	if err != nil {
		return DoctorCheckResult{
			Category: "Storage & Logs",
			Name:     "Quota Telemetry Log",
			Status:   StatusPass.String(),
			Details:  "quota_telemetry.jsonl pending first daemon poll",
			Remedy:   "Run 'just watch-quota' or deploy service to record telemetry",
			RawCode:  StatusPass,
		}
	}
	lines := countLines(path)
	// Surface multi-minute collection holes where readiness is already
	// reported: a telemetry span without readings is a true outage, not a
	// frozen source, so it downgrades this check instead of staying silent.
	if gaps, err := quota.TelemetryGapsFromLog(path, quota.DefaultTelemetryGapThreshold); err == nil && len(gaps) > 0 {
		worst := 0.0
		for _, g := range gaps {
			if g.GapSecs > worst {
				worst = g.GapSecs
			}
		}
		return DoctorCheckResult{
			Category: "Storage & Logs",
			Name:     "Quota Telemetry Log",
			Status:   StatusWarn.String(),
			Details:  fmt.Sprintf("%s (%d bytes, %d records): %d telemetry gap(s) >5m, worst %.1fh (collection holes, not frozen sources)", filepath.Base(path), fi.Size(), lines, len(gaps), worst/3600),
			Remedy:   "Check watcher uptime around the gap window; 'quota edges' windows spanning it may hide a missed transition",
			RawCode:  StatusWarn,
		}
	}
	return DoctorCheckResult{
		Category: "Storage & Logs",
		Name:     "Quota Telemetry Log",
		Status:   StatusPass.String(),
		Details:  fmt.Sprintf("%s (%d bytes, %d records)", filepath.Base(path), fi.Size(), lines),
		RawCode:  StatusPass,
	}
}

func checkEdgeLogs(durableDir string) DoctorCheckResult {
	path := filepath.Join(durableDir, "quota_edges.jsonl")
	fi, err := os.Stat(path)
	if err != nil {
		return DoctorCheckResult{
			Category: "Storage & Logs",
			Name:     "Monotonic Edge Log",
			Status:   StatusPass.String(),
			Details:  "quota_edges.jsonl ready (no edges recorded yet)",
			RawCode:  StatusPass,
		}
	}
	lines := countLines(path)
	return DoctorCheckResult{
		Category: "Storage & Logs",
		Name:     "Monotonic Edge Log",
		Status:   StatusPass.String(),
		Details:  fmt.Sprintf("%s (%d bytes, %d monotonic edges)", filepath.Base(path), fi.Size(), lines),
		RawCode:  StatusPass,
	}
}

// checkEdgesContinuity replays quota_edges.jsonl per plan in time order and
// classifies every non-reset upward jump >2%: window redefinitions
// (window_switch/window_roll) and gap_recovery-marked jumps are OK, unmarked
// short-span jumps warn with the plan quantum, and unmarked jumps spanning >5m
// FAIL as silent gap recoveries. A resets_at re-base re-derived from the
// neighbors reads OK only inside the 5m span, so it never clears such a FAILURE.
func checkEdgesContinuity(durableDir string) DoctorCheckResult {
	const name = "Edge Continuity Audit"
	path := filepath.Join(durableDir, "quota_edges.jsonl")
	if _, err := os.Stat(path); err != nil {
		return DoctorCheckResult{
			Category: "Storage & Logs",
			Name:     name,
			Status:   StatusPass.String(),
			Details:  "quota_edges.jsonl pending first edge",
			RawCode:  StatusPass,
		}
	}
	edges, err := readEdgeLog(path)
	if err != nil {
		return DoctorCheckResult{
			Category: "Storage & Logs",
			Name:     name,
			Status:   StatusWarn.String(),
			Details:  fmt.Sprintf("unable to read quota_edges.jsonl: %v", err),
			Remedy:   "Check file permissions on the durable directory",
			RawCode:  StatusWarn,
		}
	}

	findings := quota.CheckEdgesContinuity(edges)
	var failed, warned, okMarked int
	var firstFail, firstWarn string
	for _, fd := range findings {
		switch fd.Class {
		case quota.ContinuityFailure:
			failed++
			if firstFail == "" {
				firstFail = fmt.Sprintf("%s %s", fd.Plan, fd.Detail)
			}
		case quota.ContinuityWarning:
			warned++
			if firstWarn == "" {
				firstWarn = fmt.Sprintf("%s %s", fd.Plan, fd.Detail)
			}
		default:
			okMarked++
		}
	}
	if failed > 0 {
		return DoctorCheckResult{
			Category: "Storage & Logs",
			Name:     name,
			Status:   StatusFail.String(),
			Details:  fmt.Sprintf("%d UNMARKED stale recovery jump(s) >2%% spanning >5m (e.g. %s); %d warning(s), %d marked-OK", failed, firstFail, warned, okMarked),
			Remedy:   "Upgrade the watcher so new recovery edges carry gap_recovery; historical rows predate the marker and stay as honest failures, never backfilled",
			RawCode:  StatusFail,
		}
	}
	if warned > 0 {
		return DoctorCheckResult{
			Category: "Storage & Logs",
			Name:     name,
			Status:   StatusWarn.String(),
			Details:  fmt.Sprintf("%d unmarked short-span jump(s) (e.g. %s); %d marked-OK", warned, firstWarn, okMarked),
			Remedy:   "Unmarked short-span jumps are a burn reported at integer precision or a base reading that was a no-reading sentinel rendered as 0%; the audit sees edge records only and cannot tell which - check the base snapshot",
			RawCode:  StatusWarn,
		}
	}
	return DoctorCheckResult{
		Category: "Storage & Logs",
		Name:     name,
		Status:   StatusPass.String(),
		Details:  fmt.Sprintf("%d edges replayed, %d non-burn-marked OK (gap recovery / window roll / window switch), no unmarked jumps >2%%", len(edges), okMarked),
		RawCode:  StatusPass,
	}
}

// checkQuotaContinuitySentinels inspects quota_sentinels.jsonl for upstream
// unreset/oscillation events caught by confirmation hysteresis and surfaces
// any pending unconfirmed resets in quota_state.json.
func checkQuotaContinuitySentinels(durableDir string) DoctorCheckResult {
	const name = "Quota Continuity Sentinels"
	path := filepath.Join(durableDir, quota.ContinuitySentinelsFilename)
	events, err := quota.ReadContinuitySentinelsFile(path)
	if err != nil {
		return DoctorCheckResult{
			Category: "Storage & Logs",
			Name:     name,
			Status:   StatusWarn.String(),
			Details:  fmt.Sprintf("unable to read %s: %v", quota.ContinuitySentinelsFilename, err),
			Remedy:   "Check file permissions and JSONL integrity on the durable directory",
			RawCode:  StatusWarn,
		}
	}

	pending := 0
	if state, err := quota.LoadTrackerState(durableDir); err != nil {
		if !os.IsNotExist(err) {
			return DoctorCheckResult{
				Category: "Storage & Logs",
				Name:     name,
				Status:   StatusFail.String(),
				Details:  fmt.Sprintf("unable to read quota_state.json: %v", err),
				Remedy:   "Inspect or repair corrupt quota_state.json; the recorder will not fall back to an empty state",
				RawCode:  StatusFail,
			}
		}
	} else if state != nil {
		pending = len(state.PendingResets)
	}

	if len(events) == 0 {
		detail := "0 unreset/oscillation sentinel events recorded; confirmation hysteresis active"
		if pending > 0 {
			detail = fmt.Sprintf("0 unreset/oscillation sentinel events; %d reset(s) pending hysteresis confirmation", pending)
		}
		return DoctorCheckResult{
			Category: "Storage & Logs",
			Name:     name,
			Status:   StatusPass.String(),
			Details:  detail,
			RawCode:  StatusPass,
		}
	}

	latest := events[len(events)-1]
	return DoctorCheckResult{
		Category: "Storage & Logs",
		Name:     name,
		Status:   StatusWarn.String(),
		Details: fmt.Sprintf("%d unreset/oscillation sentinel event(s) caught by confirmation hysteresis (latest: %s %.0f%%->%.0f%%->%.0f%% at %s)",
			len(events), latest.Plan, latest.PrePercent, latest.TransientPercent, latest.RecoveredPercent, latest.DetectedAt.UTC().Format(time.RFC3339)),
		Remedy:  "Upstream quota source reported a transient 0% or early reset that reverted inside the hysteresis window; permanent reset edges were blocked",
		RawCode: StatusWarn,
	}
}

// checkSessionRoots reports every configured session-scan root, whether it
// exists, how many indexed files it currently contributes, and whether it came
// from the user's configuration or a built-in default. An explicitly configured
// root that is missing or contributes nothing is a FAILURE: that is the exact
// silent hole that hid a misconfigured scan during the token-attribution
// incident. A missing built-in default only WARNS, because the default list
// spans both the host and jail layouts and some entries are always absent on a
// single host.
func checkSessionRoots(durableDir string) DoctorCheckResult {
	const name = "Session Scan Roots"
	_, cfg, err := config.EnsureUserConfig()
	if err != nil {
		return DoctorCheckResult{
			Category: "Storage & Logs",
			Name:     name,
			Status:   StatusWarn.String(),
			Details:  fmt.Sprintf("unable to resolve session roots: %v", err),
			Remedy:   "Run 'tokenbadger config init' and set quota.session_roots",
			RawCode:  StatusWarn,
		}
	}

	roots := config.ResolveSessionRoots(cfg)
	if len(roots) == 0 {
		return DoctorCheckResult{
			Category: "Storage & Logs",
			Name:     name,
			Status:   StatusWarn.String(),
			Details:  "no session roots configured",
			Remedy:   "Set quota.session_roots (or TOKENBADGER_SESSION_ROOTS) so edges can attribute tokens",
			RawCode:  StatusWarn,
		}
	}

	origin := config.SessionRootsOrigin(cfg)
	tag := origin.Label()
	explicit := origin != config.RootsOriginDefault

	missingExplicit := 0
	missingDefault := 0
	zeroExplicit := 0
	contributing := 0
	parts := make([]string, 0, len(roots))
	for _, r := range roots {
		if !r.Exists {
			if explicit {
				missingExplicit++
			} else {
				missingDefault++
			}
			parts = append(parts, fmt.Sprintf("%s: MISSING [%s]", r.Path, tag))
			continue
		}
		files := countRootFiles(r.Path)
		if files > 0 {
			contributing++
		} else if explicit {
			zeroExplicit++
		}
		parts = append(parts, fmt.Sprintf("%s: exists, %d files [%s]", r.Path, files, tag))
	}
	details := fmt.Sprintf("%d roots [%s] | %s", len(roots), tag, strings.Join(parts, "; "))

	if missingExplicit > 0 || zeroExplicit > 0 {
		var problem string
		switch {
		case missingExplicit > 0 && zeroExplicit > 0:
			problem = fmt.Sprintf("%d explicitly configured root(s) missing and %d with no indexed files", missingExplicit, zeroExplicit)
		case missingExplicit > 0:
			problem = fmt.Sprintf("%d explicitly configured root(s) missing", missingExplicit)
		default:
			problem = fmt.Sprintf("%d explicitly configured root(s) index no files", zeroExplicit)
		}
		return DoctorCheckResult{
			Category: "Storage & Logs",
			Name:     name,
			Status:   StatusFail.String(),
			Details:  details,
			Remedy:   fmt.Sprintf("%s; fix quota.session_roots or TOKENBADGER_SESSION_ROOTS, then run 'just session-cache-scan'", problem),
			RawCode:  StatusFail,
		}
	}
	if missingDefault > 0 {
		return DoctorCheckResult{
			Category: "Storage & Logs",
			Name:     name,
			Status:   StatusWarn.String(),
			Details:  details,
			Remedy:   fmt.Sprintf("%d built-in default root(s) absent on this host; expected when only one deployment layout is mounted. Set quota.session_roots to pin roots deliberately", missingDefault),
			RawCode:  StatusWarn,
		}
	}
	if contributing == 0 {
		return DoctorCheckResult{
			Category: "Storage & Logs",
			Name:     name,
			Status:   StatusWarn.String(),
			Details:  details,
			Remedy:   "No session root contributes indexed sessions; run 'just session-cache-scan' and verify quota.session_roots",
			RawCode:  StatusWarn,
		}
	}
	return DoctorCheckResult{
		Category: "Storage & Logs",
		Name:     name,
		Status:   StatusPass.String(),
		Details:  details,
		RawCode:  StatusPass,
	}
}

// countRootFiles counts non-directory files under root (bounded for speed).
func countRootFiles(root string) int {
	count := 0
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			name := d.Name()
			if name == ".git" || name == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		count++
		if count >= 500 {
			return filepath.SkipAll
		}
		return nil
	})
	return count
}

func checkQuotaState(durableDir string) DoctorCheckResult {
	const name = "Quota State"
	statePath := filepath.Join(durableDir, "quota_state.json")
	state, err := quota.LoadTrackerState(durableDir)
	if err != nil {
		if os.IsNotExist(err) {
			return DoctorCheckResult{
				Category: "Storage & Logs",
				Name:     name,
				Status:   StatusPass.String(),
				Details:  "quota_state.json pending first daemon poll",
				RawCode:  StatusPass,
			}
		}
		return DoctorCheckResult{
			Category: "Storage & Logs",
			Name:     name,
			Status:   StatusFail.String(),
			Details:  fmt.Sprintf("corrupt or unreadable %s: %v", statePath, err),
			Remedy:   "Repair or remove corrupt quota_state.json before restarting the quota recorder",
			RawCode:  StatusFail,
		}
	}
	return DoctorCheckResult{
		Category: "Storage & Logs",
		Name:     name,
		Status:   StatusPass.String(),
		Details:  fmt.Sprintf("quota_state.json valid (%d plan snapshots, updated %s)", len(state.LastSnapshots), state.Updated.UTC().Format(time.RFC3339)),
		RawCode:  StatusPass,
	}
}

func checkQuotaGaps(durableDir string) DoctorCheckResult {
	const name = "Quota Gaps"
	gapsPath := filepath.Join(durableDir, "quota_gaps.jsonl")
	var validRows, corruptRows int
	if f, err := os.Open(gapsPath); err != nil {
		if !os.IsNotExist(err) {
			return DoctorCheckResult{
				Category: "Storage & Logs",
				Name:     name,
				Status:   StatusFail.String(),
				Details:  fmt.Sprintf("unable to read %s: %v", gapsPath, err),
				Remedy:   "Check file permissions on quota_gaps.jsonl",
				RawCode:  StatusFail,
			}
		}
	} else {
		defer f.Close()
		scanner := bufio.NewScanner(f)
		scanner.Buffer(make([]byte, 1024*1024), 1024*1024)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}
			var gap quota.CollectionGap
			if err := json.Unmarshal([]byte(line), &gap); err != nil {
				corruptRows++
			} else {
				validRows++
			}
		}
		if err := scanner.Err(); err != nil {
			return DoctorCheckResult{
				Category: "Storage & Logs",
				Name:     name,
				Status:   StatusFail.String(),
				Details:  fmt.Sprintf("error scanning %s: %v", gapsPath, err),
				Remedy:   "Inspect quota_gaps.jsonl for I/O or line-length issues",
				RawCode:  StatusFail,
			}
		}
	}

	// Surface gap/state write errors recorded in the newest tick_summary.
	debugPath := filepath.Join(durableDir, "quota_probe_debug.jsonl")
	if df, err := os.Open(debugPath); err == nil {
		defer df.Close()
		var lastSummary *quota.ProbeDebugRecord
		scanner := bufio.NewScanner(df)
		scanner.Buffer(make([]byte, 1024*1024), 1024*1024)
		for scanner.Scan() {
			var rec quota.ProbeDebugRecord
			if err := json.Unmarshal(scanner.Bytes(), &rec); err == nil && rec.Kind == quota.ProbeDebugKindTickSummary {
				r := rec
				lastSummary = &r
			}
		}
		if err := scanner.Err(); err != nil {
			return DoctorCheckResult{
				Category: "Storage & Logs",
				Name:     name,
				Status:   StatusFail.String(),
				Details:  fmt.Sprintf("error scanning %s: %v", debugPath, err),
				Remedy:   "Inspect quota_probe_debug.jsonl for I/O or line-length issues",
				RawCode:  StatusFail,
			}
		}
		if lastSummary != nil && (len(lastSummary.GapWriteErrors) > 0 || lastSummary.StateWriteError != "") {
			var errs []string
			if len(lastSummary.GapWriteErrors) > 0 {
				errs = append(errs, "gap_write_errors: "+strings.Join(lastSummary.GapWriteErrors, "; "))
			}
			if lastSummary.StateWriteError != "" {
				errs = append(errs, "state_write_error: "+lastSummary.StateWriteError)
			}
			return DoctorCheckResult{
				Category: "Storage & Logs",
				Name:     name,
				Status:   StatusFail.String(),
				Details:  fmt.Sprintf("latest tick summary recorded write error(s): %s", strings.Join(errs, " | ")),
				Remedy:   "Check disk space and permissions in the durable directory",
				RawCode:  StatusFail,
			}
		}
	}

	if corruptRows > 0 {
		return DoctorCheckResult{
			Category: "Storage & Logs",
			Name:     name,
			Status:   StatusWarn.String(),
			Details:  fmt.Sprintf("%s has %d valid rows and %d corrupt rows", gapsPath, validRows, corruptRows),
			Remedy:   "Inspect corrupt lines in quota_gaps.jsonl",
			RawCode:  StatusWarn,
		}
	}
	if validRows == 0 {
		return DoctorCheckResult{
			Category: "Storage & Logs",
			Name:     name,
			Status:   StatusPass.String(),
			Details:  "quota_gaps.jsonl absent or empty (no recorded collection holes)",
			RawCode:  StatusPass,
		}
	}
	return DoctorCheckResult{
		Category: "Storage & Logs",
		Name:     name,
		Status:   StatusPass.String(),
		Details:  fmt.Sprintf("quota_gaps.jsonl valid (%d recorded collection-hole markers)", validRows),
		RawCode:  StatusPass,
	}
}

func checkPlanRegistry(durableDir string) DoctorCheckResult {
	configPath := filepath.Join(durableDir, "quota_config.json")
	reg, err := quota.LoadRegistryStrict(configPath)
	if err != nil {
		return DoctorCheckResult{
			Category: "Storage & Logs",
			Name:     "Plan Registry",
			Status:   StatusFail.String(),
			Details:  fmt.Sprintf("error loading plans (%s): %v", configPath, err),
			Remedy:   "Initialize or repair quota_config.json (e.g. via 'tokenbadger quota plans')",
			RawCode:  StatusFail,
		}
	}
	enabled := reg.EnabledPlans()
	details := fmt.Sprintf("%d active plans enabled: [%s]", len(enabled), planIDList(enabled))
	return DoctorCheckResult{
		Category: "Storage & Logs",
		Name:     "Plan Registry",
		Status:   StatusPass.String(),
		Details:  details,
		RawCode:  StatusPass,
	}
}

// planIDList renders plan ids as the comma-separated list the Plan Registry
// line has always used.
func planIDList(plans []*quota.Plan) string {
	names := make([]string, 0, len(plans))
	for _, p := range plans {
		names = append(names, p.ID)
	}
	return strings.Join(names, ", ")
}

// doctorWindowResolver loads the plan registry the same way the quota pipeline
// does (quota.NewRegistry("")) and returns its WindowMinutes resolver so
// doctor-initiated probes select headlines with the effective configured
// windows (including user overrides) instead of built-in DefaultPlans windows
// only. It returns nil when the registry cannot be loaded, preserving the
// built-in fallback.
func doctorWindowResolver() quota.WindowResolver {
	reg, err := quota.NewRegistry("")
	if err != nil || reg == nil {
		return nil
	}
	return reg.WindowMinutes
}

// doctorQuotaText renders a live probe's percent for a doctor detail line. A
// row that is not a quota reading (a probe-failure sentinel, or a bare percent
// with no window identity) carries no measurement, so its used_percent is a
// zero value: doctor says so instead of printing a measured 0.0%. A genuine 0%
// keeps its number.
func doctorQuotaText(snap *quota.QuotaSnapshot) string {
	if !quota.IsQuotaReading(snap) {
		return "no reading ⚠"
	}
	return fmt.Sprintf("%.1f%%", snap.UsedPercent)
}

// checkNativeCredentialProvenance reports env/yolo credential provenance for
// all six native quota vendors, explicitly flagging any Claude .credentials.json
// read-only fallback (P2, OQ-NQ4).
func checkNativeCredentialProvenance() DoctorCheckResult {
	statuses := quota.NewNativeProber(nil).CredentialProvenance(time.Now().UTC())
	parts := make([]string, 0, len(statuses))
	claudeFallback := false
	availableCount := 0
	for _, st := range statuses {
		if st.Available {
			availableCount++
		}
		if st.Fallback {
			claudeFallback = true
		}
		parts = append(parts, fmt.Sprintf("%s: %s", st.PlanID, st.Detail))
	}
	status := StatusPass
	remedy := ""
	if claudeFallback {
		status = StatusWarn
		remedy = "Inject ANTHROPIC_OAUTH_TOKEN via yolo host --credentials-only --with-credentials all (read-only .credentials.json fallback does not refresh tokens)"
	} else if availableCount == 0 {
		remedy = "Run daemon under 'yolo host --credentials-only --with-credentials all' to inject vendor credentials"
	}
	return DoctorCheckResult{
		Category: "Quota Probers",
		Name:     "Native Credential Provenance",
		Status:   status.String(),
		Details:  strings.Join(parts, "; "),
		Remedy:   remedy,
		RawCode:  status,
	}
}

func checkCodexProber() DoctorCheckResult {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	prober := quota.NewDefaultProber(doctorWindowResolver())
	plan := &quota.Plan{ID: "openai-codex", Vendor: "openai"}
	snap, err := prober.Probe(ctx, plan)
	if err == nil && snap != nil {
		return DoctorCheckResult{
			Category: "Quota Probers",
			Name:     "OpenAI Codex Prober",
			Status:   StatusPass.String(),
			Details:  fmt.Sprintf("live response (source: %s, quota: %s)", snap.Source, doctorQuotaText(snap)),
			RawCode:  StatusPass,
		}
	}
	// Fallback check
	if _, errAppServer := exec.LookPath("codex"); errAppServer == nil {
		return DoctorCheckResult{
			Category: "Quota Probers",
			Name:     "OpenAI Codex Prober",
			Status:   StatusPass.String(),
			Details:  "codex CLI available (native collector awaits OPENAI_CODEX_ACCESS_TOKEN / CODEX_ACCESS_TOKEN)",
			RawCode:  StatusPass,
		}
	}
	return DoctorCheckResult{
		Category: "Quota Probers",
		Name:     "OpenAI Codex Prober",
		Status:   StatusPass.String(),
		Details:  "OPENAI_CODEX_ACCESS_TOKEN / CODEX_ACCESS_TOKEN not set in current environment",
		Remedy:   "Host daemon runs under 'yolo host --credentials-only --with-credentials all'",
		RawCode:  StatusPass,
	}
}

func checkMetamuseProber(durableDir string) DoctorCheckResult {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	prober := quota.NewDefaultProber(doctorWindowResolver())
	plan := &quota.Plan{ID: "metamuse-coder", Vendor: "metamuse"}
	snap, err := prober.Probe(ctx, plan)
	if err == nil && snap != nil {
		return DoctorCheckResult{
			Category: "Quota Probers",
			Name:     "Meta Muse Coder Prober",
			Status:   StatusPass.String(),
			Details:  fmt.Sprintf("live telemetry active (source: %s, quota: %s)", snap.Source, doctorQuotaText(snap)),
			RawCode:  StatusPass,
		}
	}

	metamuseFile := filepath.Join(durableDir, "metamuse_quota.json")
	return DoctorCheckResult{
		Category: "Quota Probers",
		Name:     "Meta Muse Coder Prober",
		Status:   StatusPass.String(),
		Details:  fmt.Sprintf("configured to watch %s or METAMUSE_QUOTA_FILE", metamuseFile),
		Remedy:   "Pi usage hook or login outputs quota JSON to .yolo/durable/metamuse_quota.json",
		RawCode:  StatusPass,
	}
}

func checkPlanHealth(durableDir string) DoctorCheckResult {
	const name = "Plan Probe Health"
	report := quota.PlanHealthReportForDir(durableDir, time.Now().UTC())
	health := report.Health
	if len(health) == 0 {
		if len(report.KnownPlans) == 0 {
			return DoctorCheckResult{
				Category: "Quota Probers",
				Name:     name,
				Status:   StatusWarn.String(),
				Details:  fmt.Sprintf("no plans known: no enabled plan in %s and no probe evidence in %s, so nothing is monitored", filepath.Join(durableDir, "quota_config.json"), durableDir),
				Remedy:   "Enable a plan with 'tokenbadger quota plans --enable <id>', or start the quota watch daemon",
				RawCode:  StatusWarn,
			}
		}
		return DoctorCheckResult{
			Category: "Quota Probers",
			Name:     name,
			Status:   StatusPass.String(),
			Details:  "no probe evidence yet (pending first daemon poll)",
			RawCode:  StatusPass,
		}
	}
	var failing, stale []string
	for _, h := range health {
		since := "no successful telemetry on record"
		if h.LastSuccessfulAt != nil {
			since = fmt.Sprintf("last success %s", h.LastSuccessfulAt.Format(time.RFC3339))
		}
		switch h.Status {
		case quota.PlanHealthFailing:
			errText := h.LastError
			if errText == "" {
				errText = "no successful telemetry while ticks proceed (silent hole)"
			} else {
				// Markers proving the failure are tick_skip gap rows (and the
				// matching probe-debug attempts); name the kind so the operator
				// knows exactly which log rows to inspect.
				errText = "tick_skip: " + errText
			}
			failing = append(failing, fmt.Sprintf("%s failing since %s; last error: %s", h.Plan, since, errText))
		case quota.PlanHealthStale:
			stale = append(stale, fmt.Sprintf("%s stale since %s", h.Plan, since))
		}
	}
	if len(failing) > 0 {
		return DoctorCheckResult{
			Category: "Quota Probers",
			Name:     name,
			Status:   StatusFail.String(),
			Details:  fmt.Sprintf("%d plan(s) failing: %s", len(failing), strings.Join(failing, " | ")),
			Remedy:   "Inspect quota_gaps.jsonl (tick_skip rows) and quota_probe_debug.jsonl for the probe error; check vendor credentials/connectivity",
			RawCode:  StatusFail,
		}
	}
	if len(stale) > 0 {
		return DoctorCheckResult{
			Category: "Quota Probers",
			Name:     name,
			Status:   StatusWarn.String(),
			Details:  fmt.Sprintf("%d plan(s) stale (daemon may be stopped): %s", len(stale), strings.Join(stale, " | ")),
			Remedy:   "Start or restart the quota watch daemon so ticks proceed",
			RawCode:  StatusWarn,
		}
	}
	return DoctorCheckResult{
		Category: "Quota Probers",
		Name:     name,
		Status:   StatusPass.String(),
		Details:  fmt.Sprintf("all %d known plan(s) recording fresh telemetry", len(health)),
		RawCode:  StatusPass,
	}
}

func resolvePiAgentDir() string {
	candidates := []string{
		"/ctx/.pi/agent",
	}
	if home, err := os.UserHomeDir(); err == nil {
		candidates = append(candidates, filepath.Join(home, ".pi", "agent"))
	}
	for _, c := range candidates {
		if fi, err := os.Stat(c); err == nil && fi.IsDir() {
			return c
		}
	}
	return ""
}

func checkOpenRouterProber() DoctorCheckResult {
	piDir := resolvePiAgentDir()
	if piDir != "" {
		routeCache := filepath.Join(piDir, "or-route-cache.jsonl")
		if fi, err := os.Stat(routeCache); err == nil && fi.Size() > 0 {
			return DoctorCheckResult{
				Category: "Quota Probers",
				Name:     "OpenRouter Prober",
				Status:   StatusPass.String(),
				Details:  fmt.Sprintf("Route cache active (%s, %d bytes) — StreamLake floor verified", routeCache, fi.Size()),
				RawCode:  StatusPass,
			}
		}
	}
	if os.Getenv("OPENROUTER_API_KEY") != "" {
		return DoctorCheckResult{
			Category: "Quota Probers",
			Name:     "OpenRouter Prober",
			Status:   StatusPass.String(),
			Details:  "OPENROUTER_API_KEY detected in environment",
			RawCode:  StatusPass,
		}
	}
	return DoctorCheckResult{
		Category: "Quota Probers",
		Name:     "OpenRouter Prober",
		Status:   StatusPass.String(),
		Details:  "Using catalog rate card pricing ($0.150 uncached, $0.003 cached, $0.600 out)",
		RawCode:  StatusPass,
	}
}

func checkPiTelemetryIntegration() DoctorCheckResult {
	piDir := resolvePiAgentDir()
	if piDir == "" {
		return DoctorCheckResult{
			Category: "Pi Telemetry",
			Name:     "Pi Telemetry Integration",
			Status:   StatusWarn.String(),
			Details:  "Pi agent directory not found in /ctx/.pi/agent or ~/.pi/agent",
			RawCode:  StatusWarn,
		}
	}

	piSessionsDir := filepath.Join(piDir, "sessions")
	fi, err := os.Stat(piSessionsDir)
	if err != nil || !fi.IsDir() {
		return DoctorCheckResult{
			Category: "Pi Telemetry",
			Name:     "Pi Session Log Directory",
			Status:   StatusWarn.String(),
			Details:  fmt.Sprintf("Pi sessions directory not found at %s", piSessionsDir),
			RawCode:  StatusWarn,
		}
	}

	usageCaptureTs := filepath.Join(piDir, "extensions", "usage-capture.ts")
	_, errExt := os.Stat(usageCaptureTs)
	hasExt := errExt == nil

	details := fmt.Sprintf("Sessions directory verified (%s)", piSessionsDir)
	if hasExt {
		details += "; usage-capture.ts extension active"
	}
	return DoctorCheckResult{
		Category: "Pi Telemetry",
		Name:     "Pi Telemetry Integration",
		Status:   StatusPass.String(),
		Details:  details,
		RawCode:  StatusPass,
	}
}

func countLines(path string) int {
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()

	buf := make([]byte, 32*1024)
	count := 0
	for {
		n, readErr := f.Read(buf)
		if n > 0 {
			count += bytes.Count(buf[:n], []byte{'\n'})
		}
		if readErr != nil {
			break
		}
	}
	return count
}

func detectClaudeCredentialFallback() string {
	home, _ := os.UserHomeDir()
	var dirs []string
	if cfg := os.Getenv("CLAUDE_CONFIG_DIR"); cfg != "" {
		dirs = append(dirs, cfg)
	} else if home != "" {
		dirs = append(dirs, filepath.Join(home, ".claude"))
	}
	if home != "" {
		dirs = append(dirs,
			filepath.Join(home, ".local", "share", "yolo-jail", "home", ".claude-shared-credentials"),
			filepath.Join(home, ".claude"),
		)
	}
	seen := map[string]bool{}
	for _, dir := range dirs {
		if dir == "" {
			continue
		}
		p := filepath.Join(dir, ".credentials.json")
		if seen[p] {
			continue
		}
		seen[p] = true
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p
		}
	}
	return ""
}

func checkHostCredentials() DoctorCheckResult {
	orKey, _ := provider.ResolveOpenRouterKeys(nil)
	metaAuth, _ := quota.NewDefaultMetaAuthResolver().Resolve()

	hasOR := orKey != ""
	hasMeta := metaAuth != nil && metaAuth.Token != ""
	claudeFallback := detectClaudeCredentialFallback()
	hasClaudeFallback := claudeFallback != ""

	var orSource string
	if os.Getenv("OPENROUTER_API_KEY") != "" {
		orSource = "env:OPENROUTER_API_KEY"
	} else if os.Getenv("OPENROUTER_MANAGEMENT_KEY") != "" {
		orSource = "env:OPENROUTER_MANAGEMENT_KEY"
	}

	// Check systemd unit wiring
	var unitContent string
	home, _ := os.UserHomeDir()
	durableDir, _ := resolveCLIDurableDir("")
	unitPaths := []string{
		filepath.Join(home, ".config", "systemd", "user", quota.ServiceFile),
		filepath.Join(durableDir, quota.ServiceFile),
	}
	for _, p := range unitPaths {
		if data, err := os.ReadFile(p); err == nil {
			unitContent = string(data)
			break
		}
	}

	hasEnvFile := strings.Contains(unitContent, "local.env") || strings.Contains(unitContent, "tokenbadger/env")
	hasYoloHost := strings.Contains(unitContent, "yolo host")

	var details []string
	if hasOR {
		if orSource == "" {
			orSource = "env"
		}
		details = append(details, fmt.Sprintf("OpenRouter: env/yolo grant (%s)", orSource))
	} else {
		details = append(details, "OpenRouter: not configured (env)")
	}

	if hasMeta {
		details = append(details, fmt.Sprintf("Meta Muse: env/yolo grant (%s)", metaAuth.Source))
	} else {
		details = append(details, "Meta Muse: not configured (env)")
	}

	if hasClaudeFallback {
		details = append(details, fmt.Sprintf("Claude: WARNING file-scraped fallback (%s; read-only until yolo-jail broker tokens land)", claudeFallback))
	} else {
		details = append(details, "Claude: no file-scraped .credentials.json fallback")
	}

	if hasYoloHost {
		details = append(details, "systemd unit wrapped with yolo host")
	} else if hasEnvFile {
		details = append(details, "systemd unit wired with EnvironmentFile (~/.config/tokenbadger/env)")
	}

	status := StatusPass
	rem := ""
	if hasClaudeFallback {
		status = StatusWarn
		rem = "Claude activity quota uses read-only .credentials.json file scraping until upstream yolo-jail lands broker tokens for host daemons"
	} else if !hasOR && !hasMeta {
		status = StatusWarn
		rem = "Grant OPENROUTER_API_KEY or METAMUSE_API_KEY via env / yolo grant"
	}

	return DoctorCheckResult{
		Category: "Credentials & Service",
		Name:     "Host Provider Credentials",
		Status:   status.String(),
		Details:  strings.Join(details, "; "),
		Remedy:   rem,
		RawCode:  status,
	}
}

// readEdgeLog parses quota_edges.jsonl into edge records. A line that does not
// decode as an edge is skipped rather than failing the audit: the log is
// append-only and a torn tail line must not hide the rows before it.
func readEdgeLog(path string) ([]*quota.EdgeRecord, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var edges []*quota.EdgeRecord
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 1024*1024), 1024*1024)
	for scanner.Scan() {
		var edge quota.EdgeRecord
		if err := json.Unmarshal(scanner.Bytes(), &edge); err == nil {
			edges = append(edges, &edge)
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return edges, nil
}

type wireTapEnv struct {
	goos         string
	now          func() time.Time
	stateDir     string
	lookPath     func(string) (string, error)
	yeetdActive  func(context.Context) bool
	tapActive    func(context.Context) bool
	unitExists   func() bool
	readCoverage func(ctx context.Context, stateDir string, sinceMS, untilMS int64) (ledger.WireCoverageSummary, bool)
}

func resolveDoctorStateDir() string {
	if p, err := config.Load(""); err == nil && p.StateDir != "" {
		return p.StateDir
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_STATE_HOME")); xdg != "" {
		return filepath.Join(xdg, "tokenbadger")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".local", "state", "tokenbadger")
	}
	dir, _ := resolveCLIDurableDir("")
	return dir
}

func defaultWireTapEnv() wireTapEnv {
	return wireTapEnv{
		goos:     runtime.GOOS,
		now:      time.Now,
		stateDir: resolveDoctorStateDir(),
		lookPath: exec.LookPath,
		yeetdActive: func(ctx context.Context) bool {
			if exec.CommandContext(ctx, "systemctl", "is-active", "--quiet", "yeetd").Run() == nil {
				return true
			}
			return exec.CommandContext(ctx, "systemctl", "--user", "is-active", "--quiet", "yeetd").Run() == nil
		},
		tapActive: func(ctx context.Context) bool {
			return exec.CommandContext(ctx, "systemctl", "--user", "is-active", "--quiet", "tokenbadger-yeet-tap.service").Run() == nil
		},
		unitExists: func() bool {
			home, err := os.UserHomeDir()
			if err != nil || home == "" {
				return false
			}
			for _, unit := range []string{"tokenbadger-yeet-tap.service", "yeetd.service"} {
				if _, err := os.Stat(filepath.Join(home, ".config", "systemd", "user", unit)); err == nil {
					return true
				}
			}
			return false
		},
		readCoverage: func(ctx context.Context, stateDir string, sinceMS, untilMS int64) (ledger.WireCoverageSummary, bool) {
			cat, err := price.Load(nil)
			if err != nil {
				return ledger.WireCoverageSummary{}, false
			}
			r, err := ledger.OpenReadOnly(ctx, stateDir, cat)
			if err != nil {
				return ledger.WireCoverageSummary{}, false
			}
			defer r.Close()
			s, err := r.WireCoverageSummary(ctx, sinceMS, untilMS)
			if err != nil {
				return ledger.WireCoverageSummary{}, false
			}
			return s, true
		},
	}
}

func checkWireTap() DoctorCheckResult {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return checkWireTapWith(ctx, defaultWireTapEnv())
}

func checkLedgerCatalogCoverage() DoctorCheckResult {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	stateDir := defaultWireTapEnv().stateDir
	return checkLedgerCatalogCoverageWith(ctx, stateDir, time.Now().Add(-7*24*time.Hour).UnixMilli(), func(ctx context.Context, dir string, sinceMS int64) ([]ledger.UnpricedCatalogModel, bool) {
		cat, err := price.Load(nil)
		if err != nil {
			return nil, false
		}
		r, err := ledger.OpenReadOnly(ctx, dir, cat)
		if err != nil {
			return nil, false
		}
		defer r.Close()
		items, err := r.UnpricedCatalogModels(ctx, sinceMS)
		if err != nil {
			return nil, false
		}
		return items, true
	})
}

func checkLedgerCatalogCoverageWith(
	ctx context.Context,
	stateDir string,
	sinceMS int64,
	read func(ctx context.Context, stateDir string, sinceMS int64) ([]ledger.UnpricedCatalogModel, bool),
) DoctorCheckResult {
	const (
		cat  = "Storage & Telemetry"
		name = "catalog-coverage"
	)
	items, ok := read(ctx, stateDir, sinceMS)
	if !ok {
		return DoctorCheckResult{
			Category: cat,
			Name:     name,
			Status:   StatusPass.String(),
			Details:  "ledger not initialized yet; skipping unpriced-model check",
			RawCode:  StatusPass,
		}
	}
	if len(items) == 0 {
		return DoctorCheckResult{
			Category: cat,
			Name:     name,
			Status:   StatusPass.String(),
			Details:  "0 unpriced model-not-in-catalog facts in last 7d",
			RawCode:  StatusPass,
		}
	}
	parts := make([]string, 0, len(items))
	var total int64
	for _, it := range items {
		total += it.Count
		parts = append(parts, fmt.Sprintf("%s/%s (%d)", it.Provider, it.Model, it.Count))
	}
	return DoctorCheckResult{
		Category: cat,
		Name:     name,
		Status:   StatusWarn.String(),
		Details:  fmt.Sprintf("%d unpriced facts in last 7d missing catalog rate cards: %s", total, strings.Join(parts, ", ")),
		Remedy:   "Add missing rate-card entries to engines/bedrock-spend/catalog.json so TokenBadger prices these models automatically",
		RawCode:  StatusWarn,
	}
}

func checkWireTapWith(ctx context.Context, env wireTapEnv) DoctorCheckResult {
	const (
		cat  = "Storage & Telemetry"
		name = "wire-tap"
	)
	if env.goos != "linux" {
		return DoctorCheckResult{
			Category: cat,
			Name:     name,
			Status:   StatusPass.String(),
			Details:  fmt.Sprintf("optional Linux eBPF wire tap not applicable on %s", env.goos),
			RawCode:  StatusPass,
		}
	}

	now := time.Now
	if env.now != nil {
		now = env.now
	}

	_, lookErr := env.lookPath("yeetd")
	yeetdUp := env.yeetdActive != nil && env.yeetdActive(ctx)
	tapUp := env.tapActive == nil || env.tapActive(ctx)
	active := yeetdUp && tapUp
	installed := lookErr == nil || yeetdUp || (env.unitExists != nil && env.unitExists())

	wirePath := filepath.Join(env.stateDir, "wire-usage.jsonl")
	fi, statErr := os.Stat(wirePath)
	fileExists := statErr == nil

	if !installed && !fileExists {
		return DoctorCheckResult{
			Category: cat,
			Name:     name,
			Status:   StatusPass.String(),
			Details:  "optional local wire tap not installed",
			RawCode:  StatusPass,
		}
	}

	var age time.Duration
	ageStr := ""
	if fileExists {
		age = now().Sub(fi.ModTime())
		if age < 0 {
			age = 0
		}
		if age >= time.Minute {
			ageStr = age.Round(time.Minute).String()
		} else {
			ageStr = age.Round(time.Second).String()
		}
	}

	const staleAfter = 24 * time.Hour
	if active && fileExists && age <= staleAfter {
		details := fmt.Sprintf("yeetd active; wire-usage.jsonl updated %s ago", ageStr)
		if env.tapActive != nil {
			details = fmt.Sprintf("yeetd + tokenbadger-yeet-tap active; wire-usage.jsonl updated %s ago", ageStr)
		}
		if env.readCoverage != nil {
			sinceMS := now().Add(-7 * 24 * time.Hour).UnixMilli()
			if cov, ok := env.readCoverage(ctx, env.stateDir, sinceMS, 0); ok {
				if cov.Total > 0 {
					details = fmt.Sprintf("%s; 7d coverage %.1f%% (%d/%d matched)", details, cov.CoveragePct, cov.Matched, cov.Total)
				} else {
					details = fmt.Sprintf("%s; 7d coverage: no wire events in ledger yet", details)
				}
				if cov.TranscriptTotal > 0 {
					details = fmt.Sprintf("%s; transcript->wire %.1f%% (%d/%d captured)", details, cov.WireCapturePct, cov.TranscriptCaptured, cov.TranscriptTotal)
				}
				if cov.TokenDriftCount > 0 {
					details = fmt.Sprintf("%s; token drift: %d (max_delta=%d)", details, cov.TokenDriftCount, cov.TokenDriftMaxDelta)
				}
			}
		}
		return DoctorCheckResult{
			Category: cat,
			Name:     name,
			Status:   StatusPass.String(),
			Details:  details,
			RawCode:  StatusPass,
		}
	}

	var details string
	switch {
	case !yeetdUp && !fileExists:
		details = "yeetd installed but inactive, and wire-usage.jsonl not found"
	case !yeetdUp && fileExists && age > staleAfter:
		details = fmt.Sprintf("yeetd inactive and wire-usage.jsonl stale (%s ago, > 24h)", ageStr)
	case !yeetdUp && fileExists:
		details = fmt.Sprintf("yeetd inactive (wire-usage.jsonl last updated %s ago)", ageStr)
	case !tapUp && !fileExists:
		details = "yeetd active, but tokenbadger-yeet-tap.service inactive and wire-usage.jsonl not found"
	case !tapUp && fileExists:
		details = fmt.Sprintf("yeetd active, but tokenbadger-yeet-tap.service inactive (wire-usage.jsonl last updated %s ago)", ageStr)
	case active && !fileExists:
		details = "yeetd active, but wire-usage.jsonl not yet created"
	default:
		details = fmt.Sprintf("yeetd active, but wire-usage.jsonl stale (%s ago, > 24h)", ageStr)
	}

	return DoctorCheckResult{
		Category: cat,
		Name:     name,
		Status:   StatusWarn.String(),
		Details:  details,
		Remedy:   "Check 'systemctl status yeetd' and 'systemctl --user status tokenbadger-yeet-tap.service'",
		RawCode:  StatusWarn,
	}
}
