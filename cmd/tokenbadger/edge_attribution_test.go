package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/quota"
)

// provenanceTestEdges is the hand-written edge log used by the provenance
// tests. edge-A is an observed edge (the log recorded its tokens), edge-B is a
// historical edge whose tokens exist only in the backfill artifact, and edge-C
// has evidence in neither.
const provenanceTestEdges = `{"plan":"metamuse-coder","edge_id":"edge-A","from_percent":10,"to_percent":11,"delta_percent":1.0,"start_time":"2026-07-01T00:00:00Z","end_time":"2026-07-01T01:00:00Z","tokens":{"total":12345,"list_cost":1.5},"models":{"gpt-6-astra":{"calls":2,"total_tokens":12345}}}
{"plan":"metamuse-coder","edge_id":"edge-B","from_percent":11,"to_percent":12,"delta_percent":1.0,"start_time":"2026-07-02T00:00:00Z","end_time":"2026-07-02T01:00:00Z"}
{"plan":"metamuse-coder","edge_id":"edge-C","from_percent":12,"to_percent":13,"delta_percent":1.0,"start_time":"2026-07-03T00:00:00Z","end_time":"2026-07-03T01:00:00Z"}
{"plan":"metamuse-coder","edge_id":"edge-D","from_percent":13,"to_percent":14,"delta_percent":1.0,"start_time":"2026-07-04T00:00:00Z","end_time":"2026-07-04T01:00:00Z","tokens":{"calls":1,"total":0,"list_cost":0}}
`

// provenanceTestArtifact maps every edge (including the observed edge-A) so a
// re-derived value is always available to test that it never wins over observed.
const provenanceTestArtifact = `{
  "generated_at": "2026-07-04T00:00:00Z",
  "rule": "edge-to-edge",
  "edges": {
    "edge-A": {"plan": "metamuse-coder", "tokens": {"total": 55555, "list_cost": 2.0}},
    "edge-B": {"plan": "metamuse-coder", "tokens": {"total": 9999, "list_cost": 0.5}, "models": {"gpt-6-astra": {"calls": 3, "total_tokens": 9999}}}
  }
}`

// provenanceTestEnv bundles the REST handler and the WebSocket delta hub
// built over the same fixture, so WS tests exercise the identical tracker,
// edge log, and attribution artifact as the REST tests.
type provenanceTestEnv struct {
	handler http.Handler
	hub     *DeltaHub
}

// newProvenanceTestEnv writes the fixture edge log into a temp durable dir
// and returns a handler/hub whose edges APIs read the given attribution
// artifact path (empty means the default durable-dir location).
func newProvenanceTestEnv(t *testing.T, artifactPath string) provenanceTestEnv {
	t.Helper()
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "config.json")
	if err := os.WriteFile(cfgPath, []byte(fmt.Sprintf(`{"durable_dir": %q}`, tmpDir)), 0644); err != nil {
		t.Fatalf("write config: %v", err)
	}
	reg, err := quota.NewRegistry(cfgPath)
	if err != nil {
		t.Fatalf("registry: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "quota_edges.jsonl"), []byte(provenanceTestEdges), 0644); err != nil {
		t.Fatalf("write edge log: %v", err)
	}
	mockProber := &quota.MockProber{Snapshots: map[string]*quota.QuotaSnapshot{
		"metamuse-coder": {Plan: "metamuse-coder", Timestamp: time.Now().UTC(), UsedPercent: 30.0},
	}}
	tracker, err := quota.NewTracker(reg, mockProber, nil)
	if err != nil {
		t.Fatalf("tracker: %v", err)
	}
	hub := NewDeltaHub(DeltaHubOptions{
		Registry:            reg,
		Prober:              mockProber,
		Tracker:             tracker,
		DurableDir:          tmpDir,
		EdgeAttributionPath: artifactPath,
	})
	return provenanceTestEnv{
		handler: NewWebHandler(WebServerOptions{
			Registry:            reg,
			Prober:              mockProber,
			Tracker:             tracker,
			Hub:                 hub,
			EdgeAttributionPath: artifactPath,
		}),
		hub: hub,
	}
}

func newProvenanceTestHandler(t *testing.T, artifactPath string) http.Handler {
	t.Helper()
	return newProvenanceTestEnv(t, artifactPath).handler
}

func fetchEdges(t *testing.T, handler http.Handler) EdgesResponse {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/quota/edges?limit=10", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/quota/edges status %d; body %s", rec.Code, rec.Body.String())
	}
	var resp EdgesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("invalid edges json: %v", err)
	}
	return resp
}

// edgeByTimestamp indexes the wire items by their end timestamp so ordering
// changes cannot make an assertion test the wrong edge.
func edgeByTimestamp(t *testing.T, resp EdgesResponse, ts string) EdgeResponseItem {
	t.Helper()
	want, err := time.Parse(time.RFC3339, ts)
	if err != nil {
		t.Fatalf("bad timestamp %q: %v", ts, err)
	}
	for _, e := range resp.Edges {
		got, err := time.Parse(time.RFC3339, e.Timestamp)
		if err == nil && got.Equal(want) {
			return e
		}
	}
	t.Fatalf("no edge with timestamp %s in %+v", ts, resp.Edges)
	return EdgeResponseItem{}
}

func TestEdgesEndpointProvenance(t *testing.T) {
	artifactDir := t.TempDir()
	artifactPath := filepath.Join(artifactDir, "edge_attribution.json")
	if err := os.WriteFile(artifactPath, []byte(provenanceTestArtifact), 0644); err != nil {
		t.Fatalf("write artifact: %v", err)
	}
	handler := newProvenanceTestHandler(t, artifactPath)
	resp := fetchEdges(t, handler)

	// Observed edge: provenance observed, values from the edge log, and the
	// artifact entry is exposed separately rather than overwriting them.
	observed := edgeByTimestamp(t, resp, "2026-07-01T01:00:00Z")
	if observed.Provenance != provenanceObserved {
		t.Fatalf("edge-A provenance = %q, want %q", observed.Provenance, provenanceObserved)
	}
	if observed.TotalTokens == nil || *observed.TotalTokens != 12345 {
		t.Fatalf("edge-A total_tokens = %v, want observed 12345", observed.TotalTokens)
	}
	if observed.Reconstructed == nil || observed.Reconstructed.TotalTokens != 55555 {
		t.Fatalf("edge-A reconstructed = %+v, want separate value 55555", observed.Reconstructed)
	}

	// Reconstructed edge: provenance reconstructed, value only from the artifact.
	reconstructed := edgeByTimestamp(t, resp, "2026-07-02T01:00:00Z")
	if reconstructed.Provenance != provenanceReconstructed {
		t.Fatalf("edge-B provenance = %q, want %q", reconstructed.Provenance, provenanceReconstructed)
	}
	if reconstructed.TotalTokens != nil {
		t.Fatalf("edge-B observed total_tokens = %d, want absent (nil, no measured value)", *reconstructed.TotalTokens)
	}
	if reconstructed.TotalListCost != nil {
		t.Fatalf("edge-B observed total_list_cost = %v, want absent (nil)", *reconstructed.TotalListCost)
	}
	if reconstructed.Reconstructed == nil || reconstructed.Reconstructed.TotalTokens != 9999 {
		t.Fatalf("edge-B reconstructed = %+v, want 9999", reconstructed.Reconstructed)
	}
	if reconstructed.Reconstructed.Models["gpt-6-astra"].TotalTokens != 9999 {
		t.Fatalf("edge-B reconstructed models = %+v", reconstructed.Reconstructed.Models)
	}

	// No evidence anywhere: stays empty, never a fabricated zero.
	none := edgeByTimestamp(t, resp, "2026-07-03T01:00:00Z")
	if none.Provenance != provenanceNone {
		t.Fatalf("edge-C provenance = %q, want %q", none.Provenance, provenanceNone)
	}
	if none.TotalTokens != nil || none.TotalListCost != nil || none.Reconstructed != nil || none.Models != nil {
		t.Fatalf("edge-C should stay empty (absent observed fields): %+v", none)
	}

	// Genuine measured zero: the log recorded a tokens breakdown whose total
	// is 0, so the wire carries an explicit 0 with provenance observed —
	// distinguishable from the absent fields of edge-B/edge-C above.
	zero := edgeByTimestamp(t, resp, "2026-07-04T01:00:00Z")
	if zero.Provenance != provenanceObserved {
		t.Fatalf("edge-D provenance = %q, want %q (measured zero is observed)", zero.Provenance, provenanceObserved)
	}
	if zero.TotalTokens == nil || *zero.TotalTokens != 0 {
		t.Fatalf("edge-D total_tokens = %v, want explicit measured 0", zero.TotalTokens)
	}
	if zero.TotalListCost == nil || *zero.TotalListCost != 0 {
		t.Fatalf("edge-D total_list_cost = %v, want explicit measured 0", zero.TotalListCost)
	}

	if resp.AttributionWarning != "" {
		t.Fatalf("unexpected attribution warning: %q", resp.AttributionWarning)
	}
}

func TestEdgesEndpointMissingArtifactDegradesGracefully(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "does-not-exist.json")
	handler := newProvenanceTestHandler(t, missing)
	resp := fetchEdges(t, handler)

	if resp.AttributionWarning != "" {
		t.Fatalf("missing artifact should not warn, got %q", resp.AttributionWarning)
	}
	for _, e := range resp.Edges {
		if e.Reconstructed != nil {
			t.Fatalf("edge %s has reconstructed data without an artifact: %+v", e.Timestamp, e.Reconstructed)
		}
	}
	if got := edgeByTimestamp(t, resp, "2026-07-01T01:00:00Z"); got.Provenance != provenanceObserved {
		t.Fatalf("observed edge provenance = %q, want observed", got.Provenance)
	}
	if got := edgeByTimestamp(t, resp, "2026-07-02T01:00:00Z"); got.Provenance != provenanceNone {
		t.Fatalf("historical edge without artifact provenance = %q, want none", got.Provenance)
	}
}

func TestEdgesEndpointMalformedArtifactWarns(t *testing.T) {
	badPath := filepath.Join(t.TempDir(), "edge_attribution.json")
	if err := os.WriteFile(badPath, []byte("{not valid json"), 0644); err != nil {
		t.Fatalf("write malformed artifact: %v", err)
	}
	handler := newProvenanceTestHandler(t, badPath)
	resp := fetchEdges(t, handler)

	if resp.AttributionWarning == "" {
		t.Fatal("malformed artifact should surface an attribution warning")
	}
	for _, e := range resp.Edges {
		if e.Reconstructed != nil {
			t.Fatalf("edge %s has reconstructed data from a malformed artifact", e.Timestamp)
		}
	}
	// Observed values are unaffected by the malformed artifact.
	if got := edgeByTimestamp(t, resp, "2026-07-01T01:00:00Z"); got.Provenance != provenanceObserved || got.TotalTokens == nil || *got.TotalTokens != 12345 {
		t.Fatalf("observed edge altered by malformed artifact: %+v", got)
	}
}

// TestEdgesEndpointAbsentVsZeroOnWire asserts the marshalled JSON itself,
// per provenance: absent observed keys for reconstructed/none, present keys
// for observed, and an explicit 0 (not absence) for a genuine measured zero.
func TestEdgesEndpointAbsentVsZeroOnWire(t *testing.T) {
	artifactPath := filepath.Join(t.TempDir(), "edge_attribution.json")
	if err := os.WriteFile(artifactPath, []byte(provenanceTestArtifact), 0644); err != nil {
		t.Fatalf("write artifact: %v", err)
	}
	handler := newProvenanceTestHandler(t, artifactPath)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/quota/edges?limit=10", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d; body %s", rec.Code, rec.Body.String())
	}
	var raw struct {
		Edges []map[string]json.RawMessage `json:"edges"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatalf("invalid edges json: %v", err)
	}
	byTS := map[string]map[string]json.RawMessage{}
	for _, e := range raw.Edges {
		byTS[string(e["timestamp"])] = e
	}
	cases := []struct {
		ts         string
		provenance string
		wantKeys   bool // total_tokens/total_list_cost present on the wire
		wantZero   bool
	}{
		{`"2026-07-02T01:00:00Z"`, provenanceReconstructed, false, false},
		{`"2026-07-03T01:00:00Z"`, provenanceNone, false, false},
		{`"2026-07-01T01:00:00Z"`, provenanceObserved, true, false},
		{`"2026-07-04T01:00:00Z"`, provenanceObserved, true, true},
	}
	for _, c := range cases {
		e, ok := byTS[c.ts]
		if !ok {
			t.Fatalf("no raw edge at %s", c.ts)
		}
		if got := string(e["provenance"]); got != `"`+c.provenance+`"` {
			t.Fatalf("edge %s provenance = %s, want %q", c.ts, got, c.provenance)
		}
		for _, k := range []string{"total_tokens", "total_list_cost"} {
			v, present := e[k]
			if present != c.wantKeys {
				t.Fatalf("edge %s (%s): %s present=%v, want %v (raw %s)", c.ts, c.provenance, k, present, c.wantKeys, v)
			}
			if c.wantZero && present && string(v) != "0" {
				t.Fatalf("edge %s: %s = %s, want explicit 0", c.ts, k, v)
			}
		}
	}

	// Models map on the wire, per provenance. EdgeResponseItem.Models is
	// map[string]quota.EdgeModelStats (`json:"models,omitempty"`), and
	// Reconstructed is *EdgeAttribution, whose exact nested shape is
	// {total_tokens, total_list_cost, models: map[string]quota.EdgeModelStats}
	// with each EdgeModelStats carrying {calls, ..., total_tokens, list_cost}.
	assertAbsent := func(ts, key string) {
		t.Helper()
		e, ok := byTS[ts]
		if !ok {
			t.Fatalf("no raw edge at %s", ts)
		}
		if v, present := e[key]; present {
			t.Fatalf("edge %s: %s must be ABSENT on the wire, got %s", ts, key, v)
		}
	}
	decodeObject := func(ts, key string, raw json.RawMessage) map[string]json.RawMessage {
		t.Helper()
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(raw, &obj); err != nil {
			t.Fatalf("edge %s: %s is not a JSON object (%s): %v", ts, key, raw, err)
		}
		return obj
	}
	assertModel := func(ts, where string, modelsRaw json.RawMessage, model string, wantCalls, wantTotal string) {
		t.Helper()
		models := decodeObject(ts, where+".models", modelsRaw)
		modelRaw, present := models[model]
		if !present {
			t.Fatalf("edge %s: %s.models missing %q (raw %s)", ts, where, model, modelsRaw)
		}
		stats := decodeObject(ts, where+".models."+model, modelRaw)
		if got := string(stats["calls"]); got != wantCalls {
			t.Fatalf("edge %s: %s.models.%s.calls = %s, want %s", ts, where, model, got, wantCalls)
		}
		if got := string(stats["total_tokens"]); got != wantTotal {
			t.Fatalf("edge %s: %s.models.%s.total_tokens = %s, want %s", ts, where, model, got, wantTotal)
		}
	}

	// Reconstructed edge (edge-B): "models" ABSENT from the edge object;
	// reconstructed{...} present WITH its models content.
	recTS := `"2026-07-02T01:00:00Z"`
	assertAbsent(recTS, "models")
	recEdge, ok := byTS[recTS]
	if !ok {
		t.Fatalf("no raw edge at %s", recTS)
	}
	recRaw, present := recEdge["reconstructed"]
	if !present {
		t.Fatalf("edge %s: reconstructed must be PRESENT on the wire", recTS)
	}
	recObj := decodeObject(recTS, "reconstructed", recRaw)
	if got := string(recObj["total_tokens"]); got != "9999" {
		t.Fatalf("edge %s: reconstructed.total_tokens = %s, want 9999", recTS, got)
	}
	if got := string(recObj["total_list_cost"]); got != "0.5" {
		t.Fatalf("edge %s: reconstructed.total_list_cost = %s, want 0.5", recTS, got)
	}
	recModelsRaw, present := recObj["models"]
	if !present {
		t.Fatalf("edge %s: reconstructed.models must be PRESENT on the wire (raw %s)", recTS, recRaw)
	}
	assertModel(recTS, "reconstructed", recModelsRaw, "gpt-6-astra", "3", "9999")

	// None edge (edge-C): "models" ABSENT, no reconstructed key.
	noneTS := `"2026-07-03T01:00:00Z"`
	assertAbsent(noneTS, "models")
	assertAbsent(noneTS, "reconstructed")

	// Observed edge (edge-A): "models" PRESENT with its recorded content.
	obsTS := `"2026-07-01T01:00:00Z"`
	obsEdge, ok := byTS[obsTS]
	if !ok {
		t.Fatalf("no raw edge at %s", obsTS)
	}
	obsModelsRaw, present := obsEdge["models"]
	if !present {
		t.Fatalf("edge %s: models must be PRESENT on the wire", obsTS)
	}
	assertModel(obsTS, "edge", obsModelsRaw, "gpt-6-astra", "2", "12345")

	// Genuine-zero observed edge (edge-D, present in this fixture):
	// total_tokens retains present == 0 (also covered by wantZero above).
	zeroTS := `"2026-07-04T01:00:00Z"`
	zeroEdge, ok := byTS[zeroTS]
	if !ok {
		t.Fatalf("no raw edge at %s", zeroTS)
	}
	if v, present := zeroEdge["total_tokens"]; !present || string(v) != "0" {
		t.Fatalf("edge %s: total_tokens present=%v value=%s, want present explicit 0", zeroTS, present, v)
	}
}

// TestEdgesEndpointAbsentVsZeroRawWireViaRealServer is strictly stronger
// than TestEdgesEndpointAbsentVsZeroOnWire above: that test drives the
// handler through httptest.NewRecorder and only checks total_tokens /
// total_list_cost presence. This test serves the real handler over a live
// httptest.NewServer, reads the raw response body, and decodes each edge
// into map[string]any so assertions are about which KEYS are on the wire
// (key absent from the map, not a decoded struct field reading zero). It
// additionally covers the models map and the reconstructed sub-object,
// which the earlier test never inspects.
func TestEdgesEndpointAbsentVsZeroRawWireViaRealServer(t *testing.T) {
	artifactPath := filepath.Join(t.TempDir(), "edge_attribution.json")
	if err := os.WriteFile(artifactPath, []byte(provenanceTestArtifact), 0644); err != nil {
		t.Fatalf("write artifact: %v", err)
	}
	srv := httptest.NewServer(newProvenanceTestHandler(t, artifactPath))
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/api/v1/quota/edges?limit=10")
	if err != nil {
		t.Fatalf("GET edges over real HTTP: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}

	var raw map[string]any
	if err := json.Unmarshal(body, &raw); err != nil {
		t.Fatalf("invalid edges json: %v; body %s", err, body)
	}
	edgesRaw, ok := raw["edges"].([]any)
	if !ok || len(edgesRaw) != 4 {
		t.Fatalf("edges = %v, want 4 raw edges; body %s", raw["edges"], body)
	}
	byTS := map[string]map[string]any{}
	for _, e := range edgesRaw {
		m, ok := e.(map[string]any)
		if !ok {
			t.Fatalf("edge is not a JSON object: %T %v", e, e)
		}
		ts, _ := m["timestamp"].(string)
		byTS[ts] = m
	}

	present := func(edge map[string]any, ts, key string) any {
		t.Helper()
		v, ok := edge[key]
		if !ok {
			t.Fatalf("edge %s: key %q must be PRESENT on the wire, keys=%v", ts, key, edge)
		}
		return v
	}
	absent := func(edge map[string]any, ts, key string) {
		t.Helper()
		if v, ok := edge[key]; ok {
			t.Fatalf("edge %s: key %q must be ABSENT on the wire (not zero), got %v", ts, key, v)
		}
	}
	num := func(edge map[string]any, ts, key string, want float64) {
		t.Helper()
		v := present(edge, ts, key)
		f, ok := v.(float64)
		if !ok || f != want {
			t.Fatalf("edge %s: %s = %v (%T), want %v", ts, key, v, v, want)
		}
	}
	provenance := func(edge map[string]any, ts, want string) {
		t.Helper()
		if got := present(edge, ts, "provenance"); got != want {
			t.Fatalf("edge %s: provenance = %v, want %q", ts, got, want)
		}
	}

	// 1. Observed, genuine recorded zero (edge-D): keys present and == 0.
	zeroTS := "2026-07-04T01:00:00Z"
	zero, ok := byTS[zeroTS]
	if !ok {
		t.Fatalf("no raw edge at %s; got %v", zeroTS, byTS)
	}
	provenance(zero, zeroTS, provenanceObserved)
	num(zero, zeroTS, "total_tokens", 0)
	num(zero, zeroTS, "total_list_cost", 0)
	// The fixture recorded no per-model breakdown for edge-D, so models is
	// omitted rather than emitted as an empty/fabricated map.
	absent(zero, zeroTS, "models")
	absent(zero, zeroTS, "reconstructed")

	// 2. Reconstructed (edge-B): observed keys absent as KEYS, derived
	// values only inside reconstructed{...}, provenance reconstructed.
	recTS := "2026-07-02T01:00:00Z"
	rec, ok := byTS[recTS]
	if !ok {
		t.Fatalf("no raw edge at %s", recTS)
	}
	provenance(rec, recTS, provenanceReconstructed)
	absent(rec, recTS, "total_tokens")
	absent(rec, recTS, "total_list_cost")
	absent(rec, recTS, "models")
	recObj, ok := present(rec, recTS, "reconstructed").(map[string]any)
	if !ok {
		t.Fatalf("edge %s: reconstructed is not an object: %v", recTS, rec["reconstructed"])
	}
	num(recObj, recTS+" reconstructed", "total_tokens", 9999)
	num(recObj, recTS+" reconstructed", "total_list_cost", 0.5)
	recModels, ok := present(recObj, recTS+" reconstructed", "models").(map[string]any)
	if !ok {
		t.Fatalf("edge %s: reconstructed.models is not an object: %v", recTS, recObj["models"])
	}
	astraRec, ok := recModels["gpt-6-astra"].(map[string]any)
	if !ok {
		t.Fatalf("edge %s: reconstructed.models missing gpt-6-astra: %v", recTS, recModels)
	}
	num(astraRec, recTS+" reconstructed.models.gpt-6-astra", "total_tokens", 9999)
	num(astraRec, recTS+" reconstructed.models.gpt-6-astra", "calls", 3)

	// 3. None (edge-C): no observed keys, no reconstructed key.
	noneTS := "2026-07-03T01:00:00Z"
	none, ok := byTS[noneTS]
	if !ok {
		t.Fatalf("no raw edge at %s", noneTS)
	}
	provenance(none, noneTS, provenanceNone)
	absent(none, noneTS, "total_tokens")
	absent(none, noneTS, "total_list_cost")
	absent(none, noneTS, "models")
	absent(none, noneTS, "reconstructed")

	// Models-map case for a measured edge (edge-A): models present on the
	// wire at top level, and the artifact value stays in reconstructed.
	obsTS := "2026-07-01T01:00:00Z"
	obs, ok := byTS[obsTS]
	if !ok {
		t.Fatalf("no raw edge at %s", obsTS)
	}
	provenance(obs, obsTS, provenanceObserved)
	num(obs, obsTS, "total_tokens", 12345)
	num(obs, obsTS, "total_list_cost", 1.5)
	obsModels, ok := present(obs, obsTS, "models").(map[string]any)
	if !ok {
		t.Fatalf("edge %s: models is not an object: %v", obsTS, obs["models"])
	}
	astraObs, ok := obsModels["gpt-6-astra"].(map[string]any)
	if !ok {
		t.Fatalf("edge %s: models missing gpt-6-astra: %v", obsTS, obsModels)
	}
	num(astraObs, obsTS+" models.gpt-6-astra", "total_tokens", 12345)
	num(astraObs, obsTS+" models.gpt-6-astra", "calls", 2)
	obsRec, ok := present(obs, obsTS, "reconstructed").(map[string]any)
	if !ok {
		t.Fatalf("edge %s: reconstructed is not an object: %v", obsTS, obs["reconstructed"])
	}
	num(obsRec, obsTS+" reconstructed", "total_tokens", 55555)
}

// TestWebSocketEdgesSnapshotAbsentVsZeroRawWire asserts the same
// absent-vs-zero key-presence contract as
// TestEdgesEndpointAbsentVsZeroRawWireViaRealServer, but on the WebSocket
// edges slice. Seam exercised: DeltaHub.sendSnapshot — the exact function
// ServeWS calls when a subscribe arrives (websocket.go sendSnapshot ->
// buildSectionSnapshot -> buildEdgesResponse -> formatEdgeItem +
// applyReconstructed, projected via projectFullSnapshot). The payload is
// captured from the client's send queue as raw JSON, so assertions are
// about which KEYS are on the WS wire, not decoded struct fields.
func TestWebSocketEdgesSnapshotAbsentVsZeroRawWire(t *testing.T) {
	artifactPath := filepath.Join(t.TempDir(), "edge_attribution.json")
	if err := os.WriteFile(artifactPath, []byte(provenanceTestArtifact), 0644); err != nil {
		t.Fatalf("write artifact: %v", err)
	}
	env := newProvenanceTestEnv(t, artifactPath)
	hub := env.hub

	sub, err := parseSubscribe([]byte(`{"type":"subscribe","sections":{"edges":{"plan":"metamuse-coder"}}}`))
	if err != nil {
		t.Fatalf("parseSubscribe: %v", err)
	}
	c := hub.newTestClient()
	defer hub.removeTestClient(c)
	c.setSub(sub)
	hub.sendSnapshot(context.Background(), c, "", 0)

	var payload []byte
	select {
	case payload = <-c.sendCh:
	case <-time.After(5 * time.Second):
		t.Fatal("WS snapshot was not queued for the subscribed client")
	}

	var msg map[string]any
	if err := json.Unmarshal(payload, &msg); err != nil {
		t.Fatalf("invalid WS snapshot json: %v; payload %s", err, payload)
	}
	if msg["type"] != "snapshot" {
		t.Fatalf("WS message type = %v, want snapshot; payload %s", msg["type"], payload)
	}
	snapshot, ok := msg["snapshot"].(map[string]any)
	if !ok {
		t.Fatalf("WS snapshot is not an object: %v", msg["snapshot"])
	}
	edgesSection, ok := snapshot["edges"].(map[string]any)
	if !ok {
		t.Fatalf("WS snapshot edges section is not an object: %v", snapshot)
	}
	edgesRaw, ok := edgesSection["edges"].([]any)
	if !ok || len(edgesRaw) != 4 {
		t.Fatalf("WS edges = %v, want 4 raw edges; payload %s", edgesSection["edges"], payload)
	}
	assertRawEdgesAbsentVsZero(t, edgesRaw, "WS snapshot")
}

// assertRawEdgesAbsentVsZero asserts the absent-vs-zero key-presence
// contract on a raw (map-decoded) edges slice from any transport surface.
func assertRawEdgesAbsentVsZero(t *testing.T, edgesRaw []any, surface string) {
	t.Helper()
	if len(edgesRaw) != 4 {
		t.Fatalf("%s edges = %v, want 4 raw edges", surface, edgesRaw)
	}
	byTS := map[string]map[string]any{}
	for _, e := range edgesRaw {
		m, ok := e.(map[string]any)
		if !ok {
			t.Fatalf("WS edge is not a JSON object: %T %v", e, e)
		}
		ts, _ := m["timestamp"].(string)
		byTS[ts] = m
	}

	present := func(edge map[string]any, ts, key string) any {
		t.Helper()
		v, ok := edge[key]
		if !ok {
			t.Fatalf("WS edge %s: key %q must be PRESENT on the wire, keys=%v", ts, key, edge)
		}
		return v
	}
	absent := func(edge map[string]any, ts, key string) {
		t.Helper()
		if v, ok := edge[key]; ok {
			t.Fatalf("WS edge %s: key %q must be ABSENT on the wire (not zero), got %v", ts, key, v)
		}
	}
	num := func(edge map[string]any, ts, key string, want float64) {
		t.Helper()
		v := present(edge, ts, key)
		f, ok := v.(float64)
		if !ok || f != want {
			t.Fatalf("WS edge %s: %s = %v (%T), want %v", ts, key, v, v, want)
		}
	}
	provenance := func(edge map[string]any, ts, want string) {
		t.Helper()
		if got := present(edge, ts, "provenance"); got != want {
			t.Fatalf("WS edge %s: provenance = %v, want %q", ts, got, want)
		}
	}

	// Observed-zero (edge-D): total_tokens/total_list_cost present and == 0.
	zeroTS := "2026-07-04T01:00:00Z"
	zero, ok := byTS[zeroTS]
	if !ok {
		t.Fatalf("no WS edge at %s; got %v", zeroTS, byTS)
	}
	provenance(zero, zeroTS, provenanceObserved)
	num(zero, zeroTS, "total_tokens", 0)
	num(zero, zeroTS, "total_list_cost", 0)
	absent(zero, zeroTS, "models")
	absent(zero, zeroTS, "reconstructed")

	// Reconstructed (edge-B): observed keys absent as KEYS, derived values
	// only inside reconstructed{...}.
	recTS := "2026-07-02T01:00:00Z"
	rec, ok := byTS[recTS]
	if !ok {
		t.Fatalf("no WS edge at %s", recTS)
	}
	provenance(rec, recTS, provenanceReconstructed)
	absent(rec, recTS, "total_tokens")
	absent(rec, recTS, "total_list_cost")
	absent(rec, recTS, "models")
	recObj, ok := present(rec, recTS, "reconstructed").(map[string]any)
	if !ok {
		t.Fatalf("WS edge %s: reconstructed is not an object: %v", recTS, rec["reconstructed"])
	}
	num(recObj, recTS+" reconstructed", "total_tokens", 9999)
	num(recObj, recTS+" reconstructed", "total_list_cost", 0.5)
	recModels, ok := present(recObj, recTS+" reconstructed", "models").(map[string]any)
	if !ok {
		t.Fatalf("WS edge %s: reconstructed.models is not an object: %v", recTS, recObj["models"])
	}
	astraRec, ok := recModels["gpt-6-astra"].(map[string]any)
	if !ok {
		t.Fatalf("WS edge %s: reconstructed.models missing gpt-6-astra: %v", recTS, recModels)
	}
	num(astraRec, recTS+" reconstructed.models.gpt-6-astra", "total_tokens", 9999)
	num(astraRec, recTS+" reconstructed.models.gpt-6-astra", "calls", 3)

	// None (edge-C): no observed keys, no reconstructed key.
	noneTS := "2026-07-03T01:00:00Z"
	none, ok := byTS[noneTS]
	if !ok {
		t.Fatalf("no WS edge at %s", noneTS)
	}
	provenance(none, noneTS, provenanceNone)
	absent(none, noneTS, "total_tokens")
	absent(none, noneTS, "total_list_cost")
	absent(none, noneTS, "models")
	absent(none, noneTS, "reconstructed")

	// Observed with models (edge-A): top-level observed keys/models present,
	// artifact value stays separate in reconstructed.
	obsTS := "2026-07-01T01:00:00Z"
	obs, ok := byTS[obsTS]
	if !ok {
		t.Fatalf("no WS edge at %s", obsTS)
	}
	provenance(obs, obsTS, provenanceObserved)
	num(obs, obsTS, "total_tokens", 12345)
	num(obs, obsTS, "total_list_cost", 1.5)
	obsModels, ok := present(obs, obsTS, "models").(map[string]any)
	if !ok {
		t.Fatalf("WS edge %s: models is not an object: %v", obsTS, obs["models"])
	}
	astraObs, ok := obsModels["gpt-6-astra"].(map[string]any)
	if !ok {
		t.Fatalf("WS edge %s: models missing gpt-6-astra: %v", obsTS, obsModels)
	}
	num(astraObs, obsTS+" models.gpt-6-astra", "total_tokens", 12345)
	num(astraObs, obsTS+" models.gpt-6-astra", "calls", 2)
	obsRec, ok := present(obs, obsTS, "reconstructed").(map[string]any)
	if !ok {
		t.Fatalf("WS edge %s: reconstructed is not an object: %v", obsTS, obs["reconstructed"])
	}
	num(obsRec, obsTS+" reconstructed", "total_tokens", 55555)
}

// TestWebSocketEdgesDeltaAbsentVsZeroRawWire asserts the same contract on
// the live WS delta slice (EdgesDelta.new_edges). Seam exercised:
// DeltaHub.checkEdgeDeltas — the exact builder broadcastTick projects via
// projectEdgesDelta into RollupDeltaMessage{deltas.edges} — marshalled to
// raw JSON. Regression test for the divergence where checkEdgeDeltas used
// formatEdgeItem without applyReconstructed, pushing reconstructed edges as
// provenance "none" with no reconstructed{...}.
func TestWebSocketEdgesDeltaAbsentVsZeroRawWire(t *testing.T) {
	artifactPath := filepath.Join(t.TempDir(), "edge_attribution.json")
	if err := os.WriteFile(artifactPath, []byte(provenanceTestArtifact), 0644); err != nil {
		t.Fatalf("write artifact: %v", err)
	}
	env := newProvenanceTestEnv(t, artifactPath)
	delta := env.hub.checkEdgeDeltas()
	if delta == nil {
		t.Fatal("checkEdgeDeltas returned nil for the fixture edge log")
	}
	raw, err := json.Marshal(delta)
	if err != nil {
		t.Fatalf("marshal edges delta: %v", err)
	}
	var wire map[string]any
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatalf("invalid edges delta json: %v", err)
	}
	edgesRaw, ok := wire["new_edges"].([]any)
	if !ok {
		t.Fatalf("WS delta new_edges is not an array: %v", wire)
	}
	assertRawEdgesAbsentVsZero(t, edgesRaw, "WS delta")
}

func TestEdgesEndpointArtifactEntryWithoutTokensAddsNothing(t *testing.T) {
	artifactPath := filepath.Join(t.TempDir(), "edge_attribution.json")
	// A syntactically valid artifact whose edge-B entry carries no tokens must
	// not produce a zero: the edge stays empty (provenance none).
	emptyEntry := `{"rule":"edge-to-edge","edges":{"edge-B":{"plan":"metamuse-coder"}}}`
	if err := os.WriteFile(artifactPath, []byte(emptyEntry), 0644); err != nil {
		t.Fatalf("write artifact: %v", err)
	}
	handler := newProvenanceTestHandler(t, artifactPath)
	resp := fetchEdges(t, handler)

	got := edgeByTimestamp(t, resp, "2026-07-02T01:00:00Z")
	if got.Provenance != provenanceNone || got.Reconstructed != nil {
		t.Fatalf("edge-B with tokenless artifact entry should stay empty: %+v", got)
	}
}
