package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/quota"
)

// checkFabricatedResets reports reset-to-zero edges that reverse on the next
// recorded observation: the signature of a probe/config failure recorded as a
// plausible 0% reading (see quota.CheckFabricatedResets). Ingest now refuses
// such a row as a comparison base, so this audit only ever names historical
// rows; they stay as recorded evidence, never backfilled.
func checkFabricatedResets(durableDir string) DoctorCheckResult {
	const name = "Fabricated Reset Audit"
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

	findings := quota.CheckFabricatedResets(edges)
	if len(findings) == 0 {
		return DoctorCheckResult{
			Category: "Storage & Logs",
			Name:     name,
			Status:   StatusPass.String(),
			Details:  fmt.Sprintf("%d edges scanned, no reset to 0%% restored its pre-reset percent on the next observation", len(edges)),
			RawCode:  StatusPass,
		}
	}

	named := make([]string, 0, 3)
	for _, f := range findings {
		if len(named) == 3 {
			break
		}
		named = append(named, fmt.Sprintf("%s %.0f%%->0%% at %s restored to %.0f%% at %s (+%s)",
			f.Plan, f.FromPercent, f.ResetAt.UTC().Format(time.RFC3339), f.RecoveredPercent,
			f.RecoveredAt.UTC().Format(time.RFC3339), formatPairSpan(f.SpanSecs)))
	}
	return DoctorCheckResult{
		Category: "Storage & Logs",
		Name:     name,
		Status:   StatusFail.String(),
		Details: fmt.Sprintf("%d fabricated reset pair(s) among %d edges (e.g. %s)",
			len(findings), len(edges), strings.Join(named, "; ")),
		Remedy:  "Ingest already refuses a no-reading row as a comparison base (quota.IsQuotaReading gates the tracker's prev), so new pairs are not written; these rows predate the guard and stay as recorded evidence, never backfilled. A consumer that reads a 0% row without applying IsQuotaReading still misreads it - re-derive from quota_telemetry.jsonl",
		RawCode: StatusFail,
	}
}

// formatPairSpan renders the reset-to-recovery span at the resolution that
// distinguishes the two live shapes: one poll (30s) versus a failure epoch
// (38m).
func formatPairSpan(secs float64) string {
	if secs >= 60 {
		return fmt.Sprintf("%.0fm", secs/60)
	}
	return fmt.Sprintf("%.0fs", secs)
}
