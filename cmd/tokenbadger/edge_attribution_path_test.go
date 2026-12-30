package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/config"
	"github.com/mschulkind-oss/tokenbadger/internal/derive"
	"github.com/mschulkind-oss/tokenbadger/internal/quota"
)

// resolverCall records one invocation of the shared edge-attribution path
// resolver, so a test can prove both the backfill writer and the edges API
// reader resolve the artifact through that one seam.
type resolverCall struct {
	cfg   *config.UserConfig
	dbDir string
	out   string
}

// withResolverSpy swaps the shared resolver for one that records every call and
// delegates to the real config.ResolveEdgeAttributionPath. It restores the
// original at test cleanup. If a future edit re-splits the default so a caller
// computes it itself, that caller stops calling this spy and the call count
// assertion below fails.
func withResolverSpy(t *testing.T) *[]resolverCall {
	t.Helper()
	orig := edgeAttributionPathResolver
	calls := &[]resolverCall{}
	edgeAttributionPathResolver = func(cfg *config.UserConfig, dbDir string) string {
		out := config.ResolveEdgeAttributionPath(cfg, dbDir)
		*calls = append(*calls, resolverCall{cfg: cfg, dbDir: dbDir, out: out})
		return out
	}
	t.Cleanup(func() { edgeAttributionPathResolver = orig })
	return calls
}

// TestEdgeAttributionPathOneSharedResolution is the shared-resolution deliverable:
// the backfill writer and the edges API reader must resolve the same artifact
// path in every configuration shape, and both must do it by calling the single
// shared resolver (proven by the spy, so a re-split cannot sneak the default
// back into one caller).
func TestEdgeAttributionPathOneSharedResolution(t *testing.T) {
	cases := []struct {
		name    string
		prepare func(t *testing.T) (cfg *config.UserConfig, dbDir, want string)
	}{
		{
			name: "config unset",
			prepare: func(t *testing.T) (*config.UserConfig, string, string) {
				dbDir := t.TempDir()
				return config.DefaultUserConfig(), dbDir, filepath.Join(dbDir, config.DefaultEdgeAttributionFile)
			},
		},
		{
			name: "explicitly configured absolute path",
			prepare: func(t *testing.T) (*config.UserConfig, string, string) {
				configured := filepath.Join(t.TempDir(), "custom-attribution.json")
				cfg := config.DefaultUserConfig()
				cfg.Quota.EdgeAttributionPath = configured
				return cfg, t.TempDir(), configured
			},
		},
		{
			name: "explicitly configured relative path resolves against db dir",
			prepare: func(t *testing.T) (*config.UserConfig, string, string) {
				dbDir := t.TempDir()
				cfg := config.DefaultUserConfig()
				cfg.Quota.EdgeAttributionPath = filepath.Join("nested", "attr.json")
				return cfg, dbDir, filepath.Join(dbDir, "nested", "attr.json")
			},
		},
		{
			name: "db-dir env override",
			prepare: func(t *testing.T) (*config.UserConfig, string, string) {
				envDir := t.TempDir()
				t.Setenv("TOKENBADGER_DB_DIR", envDir)
				t.Setenv("TOKENBADGER_CONFIG", filepath.Join(t.TempDir(), "config.json"))
				reg, err := quota.NewRegistry("")
				if err != nil {
					t.Fatalf("registry: %v", err)
				}
				dbDir := reg.DurableDir()
				if dbDir != envDir {
					t.Fatalf("registry db dir = %q, want env override %q", dbDir, envDir)
				}
				return config.DefaultUserConfig(), dbDir, filepath.Join(envDir, config.DefaultEdgeAttributionFile)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			calls := withResolverSpy(t)
			cfg, dbDir, want := tc.prepare(t)

			writer := edgeAttributionWritePath("", cfg, dbDir)
			if len(*calls) != 1 {
				t.Fatalf("backfill writer resolved the path itself %d time(s) through the shared resolver; want exactly 1", len(*calls))
			}
			reader := edgeAttributionReadPath(cfg, dbDir)
			if len(*calls) != 2 {
				t.Fatalf("edges API reader did not resolve through the shared resolver (total calls %d); want 2", len(*calls))
			}

			if writer != reader {
				t.Fatalf("writer path %q != reader path %q: the artifact would be written where the API does not read", writer, reader)
			}
			if writer != (*calls)[0].out || reader != (*calls)[1].out {
				t.Fatalf("resolution did not go through the shared resolver: calls=%+v writer=%q reader=%q", *calls, writer, reader)
			}
			if writer != want {
				t.Fatalf("resolved path = %q, want %q", writer, want)
			}
		})
	}

	// An explicit CLI override (--out) wins for the writer and does not consult
	// the shared resolver; the reader keeps the shared default. This is the one
	// documented divergence, and it is deliberate: --out is an explicit choice.
	calls := withResolverSpy(t)
	cfg := config.DefaultUserConfig()
	dbDir := t.TempDir()
	if got := edgeAttributionWritePath("/tmp/operator-choice.json", cfg, dbDir); got != "/tmp/operator-choice.json" {
		t.Fatalf("--out override = %q, want the explicit path", got)
	}
	if len(*calls) != 0 {
		t.Fatalf("an explicit --out should not consult the shared resolver, got %d call(s)", len(*calls))
	}
}

// TestEdgesAPIReadersResolveThroughSharedHelper guards the reader entry
// point: if it computes its own default instead of calling the shared
// resolver, the spy records fewer calls and this fails.
func TestEdgesAPIReadersResolveThroughSharedHelper(t *testing.T) {
	calls := withResolverSpy(t)
	dbDir := t.TempDir()
	t.Setenv("TOKENBADGER_DB_DIR", dbDir)
	t.Setenv("TOKENBADGER_CONFIG", filepath.Join(t.TempDir(), "config.json"))
	reg, err := quota.NewRegistry(filepath.Join(t.TempDir(), "quota_config.json"))
	if err != nil {
		t.Fatalf("registry: %v", err)
	}
	reg.SetDurableDir(dbDir)

	_ = NewWebHandler(WebServerOptions{Registry: reg, EdgeAttributionPath: ""})
	if len(*calls) != 1 {
		t.Fatalf("web handler did not resolve through the shared helper (calls=%d)", len(*calls))
	}

	want := filepath.Join(dbDir, config.DefaultEdgeAttributionFile)
	for _, c := range *calls {
		if c.out != want {
			t.Fatalf("reader resolved %q, want %q", c.out, want)
		}
	}
}

// backfillPathTestEdge is one historical edge whose window contains the single
// session turn the fixture indexes, so the backfill has something to attribute.
const backfillPathTestEdge = `{"plan":"openai-codex","edge_id":"edge-1","from_percent":10,"to_percent":12,"delta_percent":2,"start_time":"2026-10-15T18:00:00Z","end_time":"2026-10-15T18:41:00Z"}
`

// e2eProvenanceEdges is the edge log for the end-to-end provenance test:
// edge-e2e-observed recorded its tokens in the log at capture time, while
// edge-e2e-reconstructed recorded none — its only evidence is the turn the
// fixture session cache holds inside its edge-to-edge window (18:20-18:41).
const e2eProvenanceEdges = `{"plan":"openai-codex","edge_id":"edge-e2e-observed","from_percent":10,"to_percent":11,"delta_percent":1,"start_time":"2026-10-15T18:00:00Z","end_time":"2026-10-15T18:20:00Z","tokens":{"calls":1,"uncached_input":7000,"output":777,"total":7777,"list_cost":0.25},"models":{"gpt-6-astra":{"calls":1,"total_tokens":7777}}}
{"plan":"openai-codex","edge_id":"edge-e2e-reconstructed","from_percent":11,"to_percent":12,"delta_percent":1,"start_time":"2026-10-15T18:20:00Z","end_time":"2026-10-15T18:41:00Z"}
`

// newBackfillPathTestTracker builds a self-contained quota environment in dbDir:
// a config whose session roots are an empty directory (so the backfill's scan is
// a no-op), the edge log, and a session cache holding one turn inside the edge
// window. It returns a tracker over that environment.
func newBackfillPathTestTracker(t *testing.T, dbDir string) *quota.Tracker {
	return newBackfillPathTestTrackerWithEdges(t, dbDir, backfillPathTestEdge)
}

func newBackfillPathTestTrackerWithEdges(t *testing.T, dbDir string, edgeLog string) *quota.Tracker {
	t.Helper()
	t.Setenv("TOKENBADGER_DB_DIR", dbDir)
	t.Setenv("TOKENBADGER_SESSION_ROOTS", "")

	userCfgPath := filepath.Join(t.TempDir(), "config.json")
	emptyRoot := t.TempDir()
	cfgJSON := fmt.Sprintf(`{"quota":{"session_roots":[%q]}}`, emptyRoot)
	if err := os.WriteFile(userCfgPath, []byte(cfgJSON), 0644); err != nil {
		t.Fatalf("write user config: %v", err)
	}
	t.Setenv("TOKENBADGER_CONFIG", userCfgPath)

	reg, err := quota.NewRegistry("")
	if err != nil {
		t.Fatalf("registry: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dbDir, "quota_edges.jsonl"), []byte(edgeLog), 0644); err != nil {
		t.Fatalf("write edge log: %v", err)
	}

	sessRoot := t.TempDir()
	sessFile := filepath.Join(sessRoot, "pi/agent/sessions/w/sess-1.jsonl")
	if err := os.MkdirAll(filepath.Dir(sessFile), 0700); err != nil {
		t.Fatalf("mkdir session: %v", err)
	}
	sessData := `{"type":"session","id":"sess-1"}` + "\n" +
		`{"type":"message","id":"t1","timestamp":"2026-10-15T18:30:00Z","message":{"role":"assistant","model":"gpt-6-astra","provider":"openai-codex","usage":{"input":1000,"output":300,"cacheRead":200,"cacheWrite":0}}}` + "\n"
	if err := os.WriteFile(sessFile, []byte(sessData), 0600); err != nil {
		t.Fatalf("write session: %v", err)
	}
	t.Setenv(config.SessionRootsEnv, sessRoot)

	tracker, err := quota.NewTracker(reg, &quota.MockProber{})
	if err != nil {
		t.Fatalf("tracker: %v", err)
	}
	return tracker
}

// TestBackfillDefaultArtifactReadByEdgesAPI is the demonstration as a regression
// test: run 'quota backfill' with NO --out, then query the edges API with no
// manual path passing, and confirm the API joins the artifact the writer emitted.
func TestBackfillDefaultArtifactReadByEdgesAPI(t *testing.T) {
	dbDir := t.TempDir()
	tracker := newBackfillPathTestTracker(t, dbDir)

	var out, diag bytes.Buffer
	if code := runQuotaBackfill([]string{"--plan", "openai-codex"}, &out, &diag, tracker); code != 0 {
		t.Fatalf("backfill exit %d; diag:\n%s", code, diag.String())
	}
	defaultPath := filepath.Join(dbDir, config.DefaultEdgeAttributionFile)
	if _, err := os.Stat(defaultPath); err != nil {
		t.Fatalf("backfill with no --out did not write %s: %v\nstdout:\n%s", defaultPath, err, out.String())
	}

	handler := NewWebHandler(WebServerOptions{
		Registry: tracker.Registry(),
	})
	resp := fetchEdges(t, handler)
	if resp.AttributionWarning != "" {
		t.Fatalf("unexpected attribution warning: %q", resp.AttributionWarning)
	}
	got := edgeByTimestamp(t, resp, "2026-10-15T18:41:00Z")
	if got.Provenance != provenanceReconstructed {
		t.Fatalf("edge provenance = %q, want %q", got.Provenance, provenanceReconstructed)
	}
	if got.Reconstructed == nil || got.Reconstructed.TotalTokens != 1500 {
		t.Fatalf("edge reconstructed = %+v, want total_tokens 1500", got.Reconstructed)
	}
}

// TestBackfillToEdgesAPIEndToEndProvenancePayload is the landed end-to-end
// evidence for the edges provenance contract, in one chain and one response:
// fixture edge log in a temp DB dir -> 'quota backfill' generates the
// attribution artifact at the default path (no --out, no manual path passing)
// -> GET /api/v1/quota/edges via the in-process HTTP handler -> assertions on
// the raw wire payload. Unlike TestEdgesEndpointProvenance (hand-written
// artifact) and TestBackfillDefaultArtifactReadByEdgesAPI (single
// reconstructed edge), this test proves both provenances together.
func TestBackfillToEdgesAPIEndToEndProvenancePayload(t *testing.T) {
	dbDir := t.TempDir()
	tracker := newBackfillPathTestTrackerWithEdges(t, dbDir, e2eProvenanceEdges)

	var out, diag bytes.Buffer
	if code := runQuotaBackfill([]string{"--plan", "openai-codex"}, &out, &diag, tracker); code != 0 {
		t.Fatalf("backfill exit %d; diag:\n%s", code, diag.String())
	}
	if _, err := os.Stat(filepath.Join(dbDir, config.DefaultEdgeAttributionFile)); err != nil {
		t.Fatalf("generated artifact missing at the default path: %v\nstdout:\n%s", err, out.String())
	}

	handler := NewWebHandler(WebServerOptions{
		Registry: tracker.Registry(),
	})
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8310/api/v1/quota/edges?limit=10", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/quota/edges status %d; body %s", rec.Code, rec.Body.String())
	}
	var raw struct {
		Edges []map[string]json.RawMessage `json:"edges"`
	}
	decodeData(t, rec.Body.Bytes(), &raw)
	byTS := map[string]map[string]json.RawMessage{}
	for _, e := range raw.Edges {
		byTS[string(e["timestamp"])] = e
	}

	// Observed edge: measured values intact on the wire, provenance observed.
	observed, ok := byTS[`"2026-10-15T18:20:00Z"`]
	if !ok {
		t.Fatalf("observed edge missing from payload: %s", rec.Body.String())
	}
	if got := string(observed["provenance"]); got != `"observed"` {
		t.Fatalf("observed edge provenance = %s, want \"observed\"", got)
	}
	if got := string(observed["total_tokens"]); got != "7777" {
		t.Fatalf("observed edge total_tokens = %s, want intact measured 7777", got)
	}

	// Reconstructed edge, in the SAME response: provenance reconstructed, the
	// re-derived values only under reconstructed{}, and the observed keys
	// absent entirely — never an observed zero beside reconstructed evidence.
	reconstructed, ok := byTS[`"2026-10-15T18:41:00Z"`]
	if !ok {
		t.Fatalf("reconstructed edge missing from payload: %s", rec.Body.String())
	}
	if got := string(reconstructed["provenance"]); got != `"reconstructed"` {
		t.Fatalf("reconstructed edge provenance = %s, want \"reconstructed\" (distinguishable from observed by this field)", got)
	}
	if _, present := reconstructed["total_tokens"]; present {
		t.Fatalf("reconstructed edge carries observed total_tokens=%s; want the key absent, not a zero", reconstructed["total_tokens"])
	}
	if _, present := reconstructed["total_list_cost"]; present {
		t.Fatalf("reconstructed edge carries observed total_list_cost=%s; want the key absent", reconstructed["total_list_cost"])
	}
	var recAttr EdgeAttribution
	if err := json.Unmarshal(reconstructed["reconstructed"], &recAttr); err != nil || recAttr.TotalTokens != 1500 {
		t.Fatalf("reconstructed edge reconstructed = %s (err %v), want total_tokens 1500 from the generated artifact", reconstructed["reconstructed"], err)
	}
	if recAttr.Models["gpt-6-astra"].TotalTokens != 1500 {
		t.Fatalf("reconstructed edge models = %+v, want gpt-6-astra 1500", recAttr.Models)
	}
}

// TestBackfillDefaultUnwritableFailsLoudly checks the failure property: when the
// resolved default path cannot be written, the command exits non-zero with a
// message naming the path and the remedy instead of silently doing nothing.
func TestBackfillDefaultUnwritableFailsLoudly(t *testing.T) {
	dbDir := t.TempDir()
	tracker := newBackfillPathTestTracker(t, dbDir)

	// An existing directory at the default artifact path makes os.WriteFile fail
	// for every user (EISDIR), independent of uid or mount mode.
	defaultPath := filepath.Join(dbDir, config.DefaultEdgeAttributionFile)
	if err := os.Mkdir(defaultPath, 0755); err != nil {
		t.Fatalf("mkdir default artifact path: %v", err)
	}

	var out, diag bytes.Buffer
	if code := runQuotaBackfill([]string{"--plan", "openai-codex"}, &out, &diag, tracker); code == 0 {
		t.Fatalf("expected a loud failure for an unwritable resolved path; stdout:\n%s", out.String())
	}
	msg := diag.String()
	if !strings.Contains(msg, defaultPath) {
		t.Fatalf("failure message does not name the resolved path %s:\n%s", defaultPath, msg)
	}
	if !strings.Contains(msg, "--out") || !strings.Contains(msg, "quota.edge_attribution_path") {
		t.Fatalf("failure message is not actionable:\n%s", msg)
	}
}

// TestAttachReconstructedAttributionAndQuotaAnalyze verifies that
// attachReconstructedAttribution merges backfilled tokens and models into empty
// edges, and that runQuotaAnalyze accepts --attribution-path to incorporate
// reconstructed tokens into model regression analysis.
func TestAttachReconstructedAttributionAndQuotaAnalyze(t *testing.T) {
	// 1. Direct unit test of attachReconstructedAttribution
	emptyEdge := &quota.EdgeRecord{
		EdgeID:       "edge-test-empty",
		Plan:         "metamuse-coder",
		DeltaPercent: 1.0,
	}
	observedEdge := &quota.EdgeRecord{
		EdgeID:       "edge-test-observed",
		Plan:         "metamuse-coder",
		DeltaPercent: 1.0,
		Tokens:       &quota.TokenBreakdown{Total: 5000},
	}
	lookup := edgeAttributionLookup{
		entries: map[string]backfillArtifactEntry{
			"edge-test-empty": {
				Tokens: &quota.TokenBreakdown{Total: 10000000},
				Models: map[string]quota.EdgeModelStats{
					"muse-spark-1.3-contributor": {TotalTokens: 10000000, Calls: 50},
				},
			},
			"edge-test-observed": {
				Tokens: &quota.TokenBreakdown{Total: 99999999},
			},
		},
	}
	edges := []*quota.EdgeRecord{emptyEdge, observedEdge}
	attachReconstructedAttribution(edges, lookup)

	if emptyEdge.Tokens == nil || emptyEdge.Tokens.Total != 10000000 {
		t.Fatalf("expected emptyEdge to receive reconstructed tokens, got %+v", emptyEdge.Tokens)
	}
	if len(emptyEdge.Models) != 1 || emptyEdge.Models["muse-spark-1.3-contributor"].Calls != 50 {
		t.Fatalf("expected emptyEdge to receive reconstructed models, got %+v", emptyEdge.Models)
	}
	if observedEdge.Tokens.Total != 5000 {
		t.Fatalf("observed edge tokens must not be overwritten, got %d", observedEdge.Tokens.Total)
	}

	// 2. CLI test: runQuotaAnalyze with --attribution-path
	dbDir := t.TempDir()
	edgeLog := `{"plan":"metamuse-coder","edge_id":"edge-cli-1","from_percent":10,"to_percent":11,"delta_percent":1,"start_time":"2026-10-15T18:00:00Z","end_time":"2026-10-15T18:20:00Z"}
{"plan":"metamuse-coder","edge_id":"edge-cli-2","from_percent":11,"to_percent":12,"delta_percent":1,"start_time":"2026-10-15T18:20:00Z","end_time":"2026-10-15T18:41:00Z"}
`
	tracker := newBackfillPathTestTrackerWithEdges(t, dbDir, edgeLog)
	attrFile := filepath.Join(dbDir, "custom_attribution.json")
	art := backfillArtifact{
		GeneratedAt: time.Now(),
		Rule:        "test",
		Edges: map[string]backfillArtifactEntry{
			"edge-cli-1": {
				Plan:   "metamuse-coder",
				Tokens: &quota.TokenBreakdown{Total: 10000000},
				Models: map[string]quota.EdgeModelStats{
					"muse-spark-1.3-contributor": {TotalTokens: 10000000, Calls: 50},
				},
			},
			"edge-cli-2": {
				Plan:   "metamuse-coder",
				Tokens: &quota.TokenBreakdown{Total: 2000000},
				Models: map[string]quota.EdgeModelStats{
					"muse-wonder-1.0-contributor": {TotalTokens: 2000000, Calls: 10},
				},
			},
		},
	}
	artBytes, err := json.Marshal(art)
	if err != nil {
		t.Fatalf("marshal art: %v", err)
	}
	if err := os.WriteFile(attrFile, artBytes, 0644); err != nil {
		t.Fatalf("write art: %v", err)
	}

	var out, diag bytes.Buffer
	code := runQuotaAnalyze([]string{"--plan", "metamuse-coder", "--attribution-path", attrFile, "--json"}, &out, &diag, tracker)
	if code != 0 {
		t.Fatalf("runQuotaAnalyze failed with code %d; stderr:\n%s", code, diag.String())
	}
	var rep derive.PlanRegressionReport
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal analyze report: %v\noutput:\n%s", err, out.String())
	}
	if rep.Status != "calibrating" {
		t.Errorf("rep.Status = %q, want calibrating", rep.Status)
	}
	if rep.BurnRates["muse-spark-1.3-contributor"].Source != "measured" {
		t.Errorf("spark burn rate source = %q, want measured", rep.BurnRates["muse-spark-1.3-contributor"].Source)
	}
	if rep.BurnRates["muse-wonder-1.0-contributor"].Source != "measured" {
		t.Errorf("wonder burn rate source = %q, want measured", rep.BurnRates["muse-wonder-1.0-contributor"].Source)
	}
}

func TestRunQuotaBackfillJSONSuppressesProseAndWrites0600(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "cfg"))
	t.Setenv("YOLO_DURABLE_DIR", dir)
	writeCollectorRootsConfig(t, []string{t.TempDir()})

	reg, err := quota.NewRegistry(filepath.Join(dir, "quota_config.json"))
	if err != nil {
		t.Fatal(err)
	}
	tracker, err := quota.NewTracker(reg, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := tracker.SetDurableDir(dir); err != nil {
		t.Fatal(err)
	}

	t0 := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	edge := &quota.EdgeRecord{
		Plan:         "openai-codex",
		EdgeID:       "e-json-1",
		FromPercent:  10,
		ToPercent:    20,
		DeltaPercent: 10,
		StartTime:    t0,
		EndTime:      t0.Add(5 * time.Minute),
		DurationSecs: 300,
		Source:       "test",
	}
	b, _ := json.Marshal(edge)
	if err := os.WriteFile(filepath.Join(dir, "quota_edges.jsonl"), append(b, '\n'), 0644); err != nil {
		t.Fatal(err)
	}

	outFile := filepath.Join(dir, "edge_attribution.json")
	var out, diag bytes.Buffer
	code := runQuotaBackfill([]string{"--plan", "openai-codex", "--out", outFile, "--json"}, &out, &diag, tracker)
	if code != 0 {
		t.Fatalf("runQuotaBackfill --json failed (%d): %s", code, diag.String())
	}
	var art backfillArtifact
	if err := json.Unmarshal(out.Bytes(), &art); err != nil {
		t.Fatalf("stdout is not valid JSON: %v\nstdout:\n%s", err, out.String())
	}
	if art.Rule != "edge-to-edge" {
		t.Fatalf("art.Rule = %q, want edge-to-edge", art.Rule)
	}
	fi, err := os.Stat(outFile)
	if err != nil {
		t.Fatalf("stat %s: %v", outFile, err)
	}
	if perm := fi.Mode().Perm(); perm != 0600 {
		t.Fatalf("artifact permissions = %o, want 0600", perm)
	}
}
