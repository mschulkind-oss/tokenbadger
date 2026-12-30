package spend

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestPriceEventMultipleGuardConflictsPreserveAllReasons(t *testing.T) {
	c, err := loadCatalog(nil)
	if err != nil {
		t.Fatal(err)
	}
	e := pricingEvent(`{"input":10,"output":5,"cacheRead":0,"cacheWrite":0}`, "global.anthropic.claude-opus-5-5")
	e.Route = ptr("us")
	e.Warnings = []string{"snapshot-usage-conflict"}
	e.BillingMetadata = &BillingMetadata{
		SchemaVersion:    1,
		Status:           "verified",
		Enriched:         true,
		Provider:         ptr("amazon-bedrock"),
		ProviderEvidence: "exact",
		Reasons:          []string{"prior-reason"},
	}

	p := PriceEvent(e, c, ReportQuery{Mode: "as_of_current_rates"})
	if p.BillingMetadata == nil {
		t.Fatal("expected billing metadata")
	}
	if p.BillingMetadata.Status != "conflict" {
		t.Fatalf("expected conflict status, got %q", p.BillingMetadata.Status)
	}
	for _, want := range []string{"prior-reason", "route-evidence-conflict", "usage-snapshot-conflict"} {
		if !slices.Contains(p.BillingMetadata.Reasons, want) {
			t.Fatalf("missing reason %q in %v", want, p.BillingMetadata.Reasons)
		}
	}
	if e.BillingMetadata.Status != "verified" || len(e.BillingMetadata.Reasons) != 1 {
		t.Fatalf("input billing metadata mutated: %+v", e.BillingMetadata)
	}
}

func TestExpandExactTilde(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		t.Skip("no user home directory")
	}
	wantHome := filepath.Clean(home)
	if got := expand("~"); got != wantHome {
		t.Fatalf("expand(~) = %q, want %q", got, wantHome)
	}
	wantSub := filepath.Join(wantHome, "sub")
	if got := expand("~/sub"); got != wantSub {
		t.Fatalf("expand(~/sub) = %q, want %q", got, wantSub)
	}
}

func TestProjectForTrailingSlashPathMap(t *testing.T) {
	project, mapped := projectFor("/workspace/app/sub", "", nil, map[string]string{
		"/workspace/app/": "/host/app",
	})
	if str(mapped) != "/host/app/sub" || str(project) != "/host/app" {
		t.Fatalf("got project=%q mapped=%q, want /host/app and /host/app/sub", str(project), str(mapped))
	}

	project, mapped = projectFor("/workspace/app/sub", "", nil, map[string]string{
		"/workspace/app/": "/host/app/",
	})
	if str(mapped) != "/host/app/sub" || str(project) != "/host/app" {
		t.Fatalf("got project=%q mapped=%q, want /host/app and /host/app/sub", str(project), str(mapped))
	}
}

func TestReplacementProgressFailedPhaseAndComplete(t *testing.T) {
	e, _, repo, _ := testEngine(t, 1)
	defer e.Close()

	job := replacementJob{Source: source{Path: filepath.Join(repo, "replacement.jsonl")}}
	if err := setting(testContext, e.db, "update_state", UpdateState{Phase: "updating"}); err != nil {
		t.Fatal(err)
	}

	// Case 1: published=true, FilesPending=0, but readErrorPaths has unreadable-source
	// while d.Sources does not include that prior source.
	err := e.transaction(testContext, func(tx sqlRunner) error {
		return replacementProgress(testContext, tx, job, discovery{}, &ScanStats{}, true, map[string]source{
			filepath.Join(repo, "missing.jsonl"): {
				Path:               filepath.Join(repo, "missing.jsonl"),
				IngestionReadError: true,
			},
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	state := mustCacheState(t, e)
	if state.Complete {
		t.Fatalf("expected Complete=false when readErrors present, got true: %+v", state)
	}
	if state.Phase != "failed" {
		t.Fatalf("expected Phase=failed when readErrors present, got %q", state.Phase)
	}
	if state.LastSuccessAt != nil {
		t.Fatalf("expected LastSuccessAt=nil on failed progress, got %v", state.LastSuccessAt)
	}

	// Case 2: incompleteDiscovery(d) is true.
	err = e.transaction(testContext, func(tx sqlRunner) error {
		return replacementProgress(testContext, tx, job, discovery{
			Warnings: []Diagnostic{{Code: "discovery-incomplete", Count: 1}},
		}, &ScanStats{}, false, map[string]source{})
	})
	if err != nil {
		t.Fatal(err)
	}
	state = mustCacheState(t, e)
	if state.Complete || state.Phase != "failed" {
		t.Fatalf("expected Complete=false Phase=failed on incomplete discovery, got Complete=%v Phase=%q", state.Complete, state.Phase)
	}
}

func TestReconcileClaudeRequestUsesCustomPricingQueryCatalog(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 2)
	defer e.Close()

	cat, err := loadCatalog(nil)
	if err != nil {
		t.Fatal(err)
	}
	customEntry := cat.Entries[0]
	customEntry.Model = "custom.test-model"
	customEntry.Route = "global"
	cat.Entries = append(cat.Entries, customEntry)
	customCatalogBytes, err := json.Marshal(cat)
	if err != nil {
		t.Fatal(err)
	}
	if err := setting(testContext, e.db, "pricing_query", ReportQuery{Catalog: customCatalogBytes}); err != nil {
		t.Fatal(err)
	}

	transcriptPath := filepath.Join(repo, ".yolo/home/claude/projects/a.jsonl")
	row := joinedClaude("msg_a", "r", 5)
	row["message"].(map[string]any)["model"] = "global.custom.test-model"
	row["route"] = "us_geo"
	writeRows(t, transcriptPath, row)
	writeRows(t, metadataPath(repo), metadataFixture("claude-session", "r", "CLAUDE_CODE_USE_BEDROCK", 1))

	mustUpdate(t, e, cfg)
	price := metadataPrice(t, e)
	if price.BillingMetadata == nil || price.BillingMetadata.Status != "conflict" {
		t.Fatalf("expected conflict status from custom catalog route check, got %+v", price.BillingMetadata)
	}
	if !slices.Contains(price.BillingMetadata.Reasons, "route-evidence-conflict") {
		t.Fatalf("expected route-evidence-conflict in %v", price.BillingMetadata.Reasons)
	}
}

func TestNormalizeResponsesMalformedCachedTokens(t *testing.T) {
	for _, tc := range []struct {
		name    string
		details map[string]any
		want    string
	}{
		{
			name:    "negative cached_tokens",
			details: map[string]any{"cached_tokens": json.Number("-1")},
			want:    "invalid-token-count",
		},
		{
			name:    "non-integer cached_tokens",
			details: map[string]any{"cached_tokens": json.Number("1.5")},
			want:    "invalid-token-count",
		},
		{
			name:    "absent cached_tokens",
			details: map[string]any{},
			want:    "missing-token-count",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := map[string]any{
				"input_tokens":         json.Number("10"),
				"output_tokens":        json.Number("2"),
				"input_tokens_details": tc.details,
			}
			toks, reasons := normalize(raw, "responses")
			if toks.CacheRead != nil {
				t.Fatalf("expected nil CacheRead, got %v", *toks.CacheRead)
			}
			if !slices.Contains(reasons, tc.want) {
				t.Fatalf("expected %q in %v", tc.want, reasons)
			}
			if tc.want == "invalid-token-count" && slices.Contains(reasons, "missing-token-count") {
				t.Fatalf("unexpected missing-token-count in %v", reasons)
			}
		})
	}
}

func TestBoundedMetadataDoesNotWasteBatchesWhenTranscriptsIdle(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 1)
	transcript := filepath.Join(repo, ".yolo/home/pi/agent/sessions/a.jsonl")
	writeRows(t, transcript, testHeader("s", repo, ""), testPi("t1", 3))
	focusedFinish(t, e, cfg, AdvanceOptions{})

	meta := filepath.Join(repo, ".yolo/home/claude/projects/.cloud-usage/claude-v2/m.jsonl")
	writeRows(t, meta, focusedV2(t, 1), focusedV2(t, 2), focusedV2(t, 3))

	for i := 0; i < 3; i++ {
		state, err := e.Advance(testContext, cfg, AdvanceOptions{MaxLines: 1, MaxBytes: 1 << 20})
		if err != nil {
			t.Fatal(err)
		}
		if state.BytesCommitted == 0 {
			t.Fatalf("batch %d wasted without committing metadata bytes: %+v", i+1, state)
		}
		wantComplete := i == 2
		if state.Complete != wantComplete {
			t.Fatalf("batch %d complete=%v, want %v", i+1, state.Complete, wantComplete)
		}
	}
}
