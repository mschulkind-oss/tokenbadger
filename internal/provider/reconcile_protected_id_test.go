package provider

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
)

func TestReconcileSessionsMatchesLocalProtectedObservationToRawGenerationID(t *testing.T) {
	t0 := time.Date(2026, 10, 10, 15, 0, 0, 0, time.UTC)
	rawID := "gen-019a-protected-match"
	protectedID := local.ProtectedIdentity(rawID)
	if protectedID == rawID || !strings.HasPrefix(protectedID, "h1:") {
		t.Fatalf("ProtectedIdentity(%q) = %q, want h1: projection", rawID, protectedID)
	}
	prompt, completion := int64(1000), int64(100)
	gens := []*UpstreamGeneration{{
		GenerationID: rawID,
		Model:        "deepseek/deepseek-v4.1-flash:floor",
		Provider:     "StreamLake",
		Cost:         0.0020,
		CreatedAt:    t0,
	}}
	obs := []local.Observation{{
		ID:        protectedID,
		Time:      t0,
		ActualUSD: strPtr("0.0020"),
		Tokens: local.Tokens{
			Input:  local.Token{Value: &prompt},
			Output: local.Token{Value: &completion},
		},
	}}

	recon, err := ReconcileSessions(gens, obs)
	if err != nil {
		t.Fatalf("ReconcileSessions failed: %v", err)
	}
	if recon.MatchedTurns != 1 || recon.NormalMatchedTurns != 1 {
		t.Fatalf("matched=%d normal=%d, want 1/1", recon.MatchedTurns, recon.NormalMatchedTurns)
	}
	if recon.ZeroLocalUsageMatches != 0 || recon.UnmatchedUpstream != 0 || recon.ProviderOnlyUnmatched != 0 {
		t.Fatalf("unexpected classification: %+v", recon)
	}
	if len(recon.Details) != 1 || recon.Details[0].GenerationID != rawID || recon.Details[0].MatchMethod != "generation_id" {
		t.Fatalf("details = %+v, want raw upstream generation ID matched exactly", recon.Details)
	}
	if recon.TotalLocalEstimatedCost != 0.0020 || recon.TotalUpstreamBilledCost != 0.0020 {
		t.Fatalf("costs local=%v upstream=%v, want 0.0020/0.0020", recon.TotalLocalEstimatedCost, recon.TotalUpstreamBilledCost)
	}

	data, err := json.Marshal(recon)
	if err != nil {
		t.Fatalf("marshal reconciliation: %v", err)
	}
	if !strings.Contains(string(data), rawID) {
		t.Fatalf("reconciliation JSON missing existing raw upstream generation ID contract: %s", data)
	}
	if strings.Contains(string(data), protectedID) {
		t.Fatalf("reconciliation JSON leaked internal protected local ID: %s", data)
	}
	obsJSON, err := json.Marshal(obs[0])
	if err != nil {
		t.Fatalf("marshal observation: %v", err)
	}
	if strings.Contains(string(obsJSON), protectedID) || strings.Contains(string(obsJSON), rawID) {
		t.Fatalf("observation JSON exposed internal identity: %s", obsJSON)
	}
}

func TestReconcileSessionsProtectedIdentityDuplicatesAndEmptyIDs(t *testing.T) {
	t0 := time.Date(2026, 10, 10, 15, 0, 0, 0, time.UTC)

	t.Run("duplicate protected observations consumed in slice order", func(t *testing.T) {
		rawID := "gen-protected-duplicate"
		protectedID := local.ProtectedIdentity(rawID)
		gens := []*UpstreamGeneration{
			{GenerationID: rawID, Model: "qwen/qwen3", Provider: "DeepInfra", Cost: 0.001, CreatedAt: t0},
			{GenerationID: rawID, Model: "qwen/qwen3", Provider: "DeepInfra", Cost: 0.001, CreatedAt: t0},
		}
		obs := []local.Observation{
			{ID: protectedID, Time: t0, ActualUSD: strPtr("0.0007")},
			{ID: protectedID, Time: t0, ActualUSD: strPtr("0.0021")},
		}
		recon, err := ReconcileSessions(gens, obs)
		if err != nil {
			t.Fatalf("ReconcileSessions failed: %v", err)
		}
		if recon.MatchedTurns != 2 || len(recon.Details) != 2 {
			t.Fatalf("matched=%d details=%d, want 2/2", recon.MatchedTurns, len(recon.Details))
		}
		if recon.Details[0].LocalCost != 0.0007 || recon.Details[1].LocalCost != 0.0021 {
			t.Fatalf("detail local costs = [%v %v], want [0.0007 0.0021]", recon.Details[0].LocalCost, recon.Details[1].LocalCost)
		}
	})

	t.Run("empty upstream and local IDs never match", func(t *testing.T) {
		gens := []*UpstreamGeneration{
			{GenerationID: "", Model: "qwen/qwen3", Provider: "DeepInfra", Cost: 0.001, CreatedAt: t0},
			{GenerationID: "gen-present", Model: "qwen/qwen3", Provider: "DeepInfra", Cost: 0.002, CreatedAt: t0},
		}
		obs := []local.Observation{
			{ID: "", Time: t0, ActualUSD: strPtr("0.009")},
		}
		recon, err := ReconcileSessions(gens, obs)
		if err != nil {
			t.Fatalf("ReconcileSessions failed: %v", err)
		}
		if recon.MatchedTurns != 0 || recon.UnmatchedUpstream != 2 || recon.ProviderOnlyUnmatched != 2 {
			t.Fatalf("matched=%d unmatched=%d provider_only=%d, want 0/2/2", recon.MatchedTurns, recon.UnmatchedUpstream, recon.ProviderOnlyUnmatched)
		}
	})
}

func TestReconcileSessionsProtectedExactIDZeroLocalUsageAbort(t *testing.T) {
	t0 := time.Date(2026, 10, 10, 15, 0, 0, 0, time.UTC)
	zero := int64(0)
	rawID := "gen-protected-abort"
	gens := []*UpstreamGeneration{{
		GenerationID: rawID,
		Model:        "deepseek/deepseek-v4.1-flash:floor",
		Provider:     "DeepInfra",
		Cost:         0.001340,
		CreatedAt:    t0,
	}}
	obs := []local.Observation{{
		ID:        local.ProtectedIdentity(rawID),
		Time:      t0,
		ActualUSD: strPtr("0"),
		Tokens: local.Tokens{
			Input:     local.Token{Value: &zero},
			Output:    local.Token{Value: &zero},
			CacheRead: local.Token{Value: &zero},
		},
	}}

	recon, err := ReconcileSessions(gens, obs)
	if err != nil {
		t.Fatalf("ReconcileSessions failed: %v", err)
	}
	if recon.MatchedTurns != 1 || recon.NormalMatchedTurns != 0 || recon.ZeroLocalUsageMatches != 1 {
		t.Fatalf("matched=%d normal=%d zero=%d, want 1/0/1", recon.MatchedTurns, recon.NormalMatchedTurns, recon.ZeroLocalUsageMatches)
	}
	if recon.ZeroLocalUsageMatchCostUSD != 0.001340 {
		t.Fatalf("zero-local-usage match cost = %v, want 0.001340", recon.ZeroLocalUsageMatchCostUSD)
	}
	if recon.UnmatchedUpstream != 0 || recon.ProviderOnlyUnmatched != 0 {
		t.Fatalf("unexpected unmatched counts: unmatched=%d provider_only=%d", recon.UnmatchedUpstream, recon.ProviderOnlyUnmatched)
	}
}

func TestReconcileSessionsProtectedExactOnlyNoHeuristic(t *testing.T) {
	t0 := time.Date(2026, 10, 10, 15, 0, 0, 0, time.UTC)
	gens := []*UpstreamGeneration{{
		GenerationID: "gen-target",
		SessionID:    "same-session",
		Model:        "qwen/qwen3",
		Provider:     "DeepInfra",
		Cost:         0.001,
		CreatedAt:    t0,
	}}
	obs := []local.Observation{
		{
			ID:        local.ProtectedIdentity("gen-other"),
			Time:      t0,
			ActualUSD: strPtr("0.001"),
		},
		{
			ID:        local.ProtectedIdentity("gen-target") + "/" + local.ProtectedIdentity("conflict-source"),
			Time:      t0,
			ActualUSD: strPtr("0.001"),
		},
	}
	recon, err := ReconcileSessions(gens, obs)
	if err != nil {
		t.Fatalf("ReconcileSessions failed: %v", err)
	}
	if recon.MatchedTurns != 0 || recon.UnmatchedUpstream != 1 || recon.ProviderOnlyUnmatched != 1 {
		t.Fatalf("matched=%d unmatched=%d provider_only=%d, want 0/1/1", recon.MatchedTurns, recon.UnmatchedUpstream, recon.ProviderOnlyUnmatched)
	}
	if len(recon.Details) != 1 || recon.Details[0].MatchMethod != "unmatched" {
		t.Fatalf("details = %+v, want only unmatched row", recon.Details)
	}
}

func TestReconcileSessionsMatchesLocalScanProtectedResponseIDs(t *testing.T) {
	root := t.TempDir()
	rawIDs := []string{"gen-scan-one", "gen-scan-two"}
	line1 := `{"type":"session","id":"session-raw"}` + "\n" +
		`{"type":"message","id":"record-1","timestamp":"2026-10-10T15:00:00Z","message":{"role":"assistant","responseId":"` + rawIDs[0] + `","model":"qwen/qwen3","provider":"openrouter","usage":{"input":10,"output":20,"cacheRead":0,"cacheWrite":0}}}` + "\n" +
		`{"type":"message","id":"record-2","timestamp":"2026-10-10T15:05:00Z","message":{"role":"assistant","responseId":"` + rawIDs[1] + `","model":"qwen/qwen3","provider":"openrouter","usage":{"input":30,"output":40,"cacheRead":0,"cacheWrite":0}}}` + "\n"
	path := filepath.Join(root, "pi", "agent", "sessions", "workspace", "a.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(line1), 0600); err != nil {
		t.Fatal(err)
	}
	cache := t.TempDir()
	homes := []local.Home{{Path: root, Repo: "projects/sample", Label: "fixture", Explicit: true}}
	gens := []*UpstreamGeneration{
		{GenerationID: rawIDs[0], Model: "qwen/qwen3", Provider: "DeepInfra", Cost: 0.001, CreatedAt: time.Date(2026, 10, 10, 15, 0, 0, 0, time.UTC)},
		{GenerationID: rawIDs[1], Model: "qwen/qwen3", Provider: "DeepInfra", Cost: 0.002, CreatedAt: time.Date(2026, 10, 10, 15, 5, 0, 0, time.UTC)},
	}

	for _, pass := range []struct {
		name     string
		cacheDir string
	}{
		{name: "scan populates cache", cacheDir: cache},
		{name: "scan reuses cache", cacheDir: cache},
	} {
		t.Run(pass.name, func(t *testing.T) {
			scan := local.Scan(local.Options{
				NoDefaults: true,
				Homes:      homes,
				CacheDir:   pass.cacheDir,
			})
			if len(scan.Observations) != 2 {
				t.Fatalf("observations=%d, want 2: %+v", len(scan.Observations), scan.Observations)
			}
			for _, o := range scan.Observations {
				if !strings.HasPrefix(o.ID, "h1:") {
					t.Fatalf("local observation ID %q is not protected", o.ID)
				}
			}
			recon, err := ReconcileSessions(gens, scan.Observations)
			if err != nil {
				t.Fatalf("ReconcileSessions failed: %v", err)
			}
			if recon.MatchedTurns != 2 || recon.NormalMatchedTurns != 2 || recon.UnmatchedUpstream != 0 {
				t.Fatalf("matched=%d normal=%d unmatched=%d, want 2/2/0", recon.MatchedTurns, recon.NormalMatchedTurns, recon.UnmatchedUpstream)
			}
			for _, detail := range recon.Details {
				if detail.MatchMethod != "generation_id" {
					t.Fatalf("detail %+v, want generation_id match", detail)
				}
			}
		})
	}
}
