package main

// S4 tests: filtered subscriptions, bounded delivery, section snapshots.
// QA payload note: fixture baseline on old code (TestZZBaselineSizes):
// full snapshot=14161 bytes, full rollup_delta=3968 bytes
// (2 plans, 50 snapshot edges / 10 delta edges, 3 repos, by_role).
// New-code projected sizes are logged by TestPayloadEfficiencyNote on the SAME fixture.

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/quota"
)

func s4FixturePlans() []PlanStatusView {
	return []PlanStatusView{
		{ID: "openai-codex", Name: "Codex", Vendor: "openai", PlanType: "weekly", UsedPercent: 31.5, Source: "prober"},
		{ID: "metamuse-coder", Name: "Metamuse", Vendor: "metamuse", PlanType: "monthly", UsedPercent: 12.0, Source: "prober"},
	}
}

func s4FixtureEdges(n int) []EdgeResponseItem {
	ts := time.Now().UTC().Format(time.RFC3339)
	out := make([]EdgeResponseItem, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, EdgeResponseItem{
			Index: i + 1, Timestamp: ts,
			PreviousPercent: float64(i), NewPercent: float64(i + 1),
			DeltaPercent: 1.0, StepClassification: "calibrated_single_step",
			Plan: "openai-codex",
		})
	}
	return out
}

func TestSubscribeQuotaFiltering(t *testing.T) {
	global := &DeltaBundle{Quota: s4FixturePlans()}
	subA, err := parseSubscribe([]byte(`{"type":"subscribe","sections":{"quota":{"plans":["openai-codex"]}}}`))
	if err != nil {
		t.Fatalf("parseSubscribe: %v", err)
	}
	projA := projectDeltaBundle(global, subA)
	if projA == nil || len(projA.Quota) != 1 || projA.Quota[0].ID != "openai-codex" {
		t.Fatalf("client A should see only openai-codex, got %+v", projA)
	}
	projLegacy := projectDeltaBundle(global, nil)
	if projLegacy == nil || len(projLegacy.Quota) != 2 {
		t.Fatalf("legacy client should see both plans, got %+v", projLegacy)
	}
}

// Every plan card renders its own plan's reading, so a real->no-reading flip
// on an unselected plan must still reach the page. The hub emits that flip at
// an unchanged percent (used_percent_known is the signal), which leaves the
// quota subscription's plan filter as the only thing that can drop it: the
// dashboard therefore subscribes with plans:null. This pins that an
// unfiltered quota subscription receives the flipped plan, and that the
// per-plan filter still narrows when a client asks for it.
func TestQuotaDeltaUnfilteredSubscriptionDeliversUnchangedPercentFlip(t *testing.T) {
	reg, _ := livenessTestRegistry(t)
	now := time.Now().UTC()
	prober := &fixedProber{snaps: map[string]*quota.QuotaSnapshot{
		"openai-codex": {Plan: "openai-codex", Timestamp: now, UsedPercent: 31.5, WindowMinutes: 10080, ResetsIn: "Resets in 3d", Source: "fixture"},
		"antigravity":  {Plan: "antigravity", Timestamp: now, UsedPercent: 0, WindowMinutes: 300, ResetsIn: "Resets in 4h 59m", Source: "fixture"},
	}}
	hub := NewDeltaHub(DeltaHubOptions{Registry: reg, Prober: prober})
	hub.InitBaseline(context.Background())

	// A real 0% becomes a no-reading tick at the same percent: the only
	// signal is the payload's own used_percent_known flag.
	prober.snaps["antigravity"] = &quota.QuotaSnapshot{
		Plan: "antigravity", Timestamp: now, UsedPercent: 0, Source: "fixture", RawText: "\u26a0",
	}
	hub.proberCache = &ProberCache{}
	flipped := hub.checkQuotaDeltas(context.Background())
	if len(flipped) != 1 || flipped[0].ID != "antigravity" || flipped[0].UsedPercentKnown {
		t.Fatalf("real->no-reading at an unchanged percent must emit one no-reading delta, got %+v", flipped)
	}

	// The shape the dashboard sends: quota unfiltered, edges still narrowed.
	sub, err := parseSubscribe([]byte(`{"type":"subscribe","sections":{"quota":{"plans":null},"edges":{"plan":"openai-codex"}}}`))
	if err != nil {
		t.Fatalf("parseSubscribe: %v", err)
	}
	proj := projectDeltaBundle(&DeltaBundle{Quota: flipped}, sub)
	if proj == nil || len(proj.Quota) != 1 {
		t.Fatalf("an unfiltered quota subscription must receive the flip, got %+v", proj)
	}
	if p := proj.Quota[0]; p.ID != "antigravity" || p.UsedPercentKnown || p.UsedPercent != 0 {
		t.Fatalf("the delivered flip must keep the no-reading payload, got %+v", p)
	}

	// The per-plan quota filter is still honoured for a client that asks for
	// it: that is exactly the narrowing the dashboard no longer requests.
	narrowed, err := parseSubscribe([]byte(`{"type":"subscribe","sections":{"quota":{"plans":["openai-codex"]}}}`))
	if err != nil {
		t.Fatalf("parseSubscribe: %v", err)
	}
	if got := projectDeltaBundle(&DeltaBundle{Quota: flipped}, narrowed); got != nil {
		t.Fatalf("a plan-filtered subscription must still drop another plan's flip, got %+v", got)
	}
}

func TestSubscribeSessionsFilteringAndByRoleOmission(t *testing.T) {
	global := &DeltaBundle{Sessions: &SessionsDelta{
		TotalSessions: 9, TotalTurns: 60, TotalTokens: 6000,
		ByRole:       map[string]quota.RoleSummary{"coordinator": {Turns: 5}, "worker": {Turns: 25}},
		UpdatedRepos: []quota.RepoSummary{{Repo: "alpha", TotalTokens: 1}, {Repo: "beta", TotalTokens: 2}},
	}}
	sub, err := parseSubscribe([]byte(`{"type":"subscribe","sections":{"sessions":{"repos":["alpha"],"include_by_role":false}}}`))
	if err != nil {
		t.Fatalf("parseSubscribe: %v", err)
	}
	proj := projectDeltaBundle(global, sub)
	if proj == nil || proj.Sessions == nil {
		t.Fatalf("expected sessions projection, got %+v", proj)
	}
	if len(proj.Sessions.ByRole) != 0 {
		t.Fatalf("ByRole must be omitted when include_by_role=false, got %v", proj.Sessions.ByRole)
	}
	if len(proj.Sessions.UpdatedRepos) != 1 || proj.Sessions.UpdatedRepos[0].Repo != "alpha" {
		t.Fatalf("expected only alpha repo, got %+v", proj.Sessions.UpdatedRepos)
	}
	// include_by_role=true keeps ByRole.
	sub2, _ := parseSubscribe([]byte(`{"type":"subscribe","sections":{"sessions":{"repos":null,"include_by_role":true}}}`))
	proj2 := projectDeltaBundle(global, sub2)
	if len(proj2.Sessions.ByRole) != 2 || len(proj2.Sessions.UpdatedRepos) != 2 {
		t.Fatalf("null repos + by_role should pass everything through, got %+v", proj2.Sessions)
	}
}

func TestEdgeCapTruncatedResume(t *testing.T) {
	global := &DeltaBundle{Edges: &EdgesDelta{NewEdges: s4FixtureEdges(250), TotalEdges: 250}}
	sub, err := parseSubscribe([]byte(`{"type":"subscribe","sections":{"edges":{"plan":"openai-codex"}}}`))
	if err != nil {
		t.Fatalf("parseSubscribe: %v", err)
	}
	proj := projectDeltaBundle(global, sub)
	if proj == nil || proj.Edges == nil {
		t.Fatalf("expected edges projection, got %+v", proj)
	}
	if len(proj.Edges.NewEdges) != maxEdgesPerMessage {
		t.Fatalf("expected cap %d, got %d", maxEdgesPerMessage, len(proj.Edges.NewEdges))
	}
	if !proj.Edges.Truncated {
		t.Fatalf("expected truncated=true when capped")
	}
	if proj.Edges.ResumeEdgeID != maxEdgesPerMessage {
		t.Fatalf("expected resume_edge_id=%d, got %d", maxEdgesPerMessage, proj.Edges.ResumeEdgeID)
	}
	raw, _ := json.Marshal(proj.Edges)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	if m["truncated"] != true || m["resume_edge_id"] == nil {
		t.Fatalf("wire form must carry truncated/resume_edge_id, got %v", m)
	}
	// Uncapped small delta has no truncation markers.
	small := &DeltaBundle{Edges: &EdgesDelta{NewEdges: s4FixtureEdges(3), TotalEdges: 3}}
	pSmall := projectDeltaBundle(small, sub)
	if pSmall.Edges.Truncated || pSmall.Edges.ResumeEdgeID != 0 {
		t.Fatalf("small delta must not be truncated: %+v", pSmall.Edges)
	}
}

func TestEdgePlanFiltering(t *testing.T) {
	edges := s4FixtureEdges(2)
	edges[1].Plan = "metamuse-coder"
	global := &DeltaBundle{Edges: &EdgesDelta{NewEdges: edges, TotalEdges: 2}}
	sub, _ := parseSubscribe([]byte(`{"type":"subscribe","sections":{"edges":{"plan":"metamuse-coder"}}}`))
	proj := projectDeltaBundle(global, sub)
	if proj == nil || proj.Edges == nil || len(proj.Edges.NewEdges) != 1 {
		t.Fatalf("expected only metamuse edge, got %+v", proj)
	}
	if proj.Edges.NewEdges[0].Plan != "metamuse-coder" {
		t.Fatalf("wrong plan: %+v", proj.Edges.NewEdges[0])
	}
}

func TestEmptyProjectionSkipped(t *testing.T) {
	global := &DeltaBundle{Quota: s4FixturePlans()}
	sub, _ := parseSubscribe([]byte(`{"type":"subscribe","sections":{"sessions":{"repos":["zzz-nope"],"include_by_role":false}}}`))
	if proj := projectDeltaBundle(global, sub); proj != nil {
		t.Fatalf("quota-only global must project to nil for sessions-only sub, got %+v", proj)
	}
}

func TestSectionSnapshotReturnsOnlySection(t *testing.T) {
	snap := &FullSnapshot{
		Quota:       &CurrentQuotaResponse{Plans: s4FixturePlans()},
		Edges:       &EdgesResponse{TotalEdges: 1, Edges: s4FixtureEdges(1)},
		Diagnostics: &DoctorReport{},
	}
	only := projectSectionSnapshot(snap, "quota", nil)
	if only.Quota == nil || only.Edges != nil || only.Sessions != nil || only.Diagnostics != nil {
		t.Fatalf("quota section snapshot must contain only quota: %+v", only)
	}
	raw, _ := json.Marshal(only)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	for _, k := range []string{"edges", "sessions", "diagnostics"} {
		if _, ok := m[k]; ok {
			t.Fatalf("wire form must omit %q, got %v", k, m)
		}
	}
	if _, ok := m["quota"]; !ok {
		t.Fatalf("wire form must include quota, got %v", m)
	}
}

func TestBoundedQueueCoalescing(t *testing.T) {
	hub := NewDeltaHub(DeltaHubOptions{RollupWindow: time.Second})
	c := hub.newTestClient()
	before := runtime.NumGoroutine()
	// Flood with coalescible totals while nobody drains (writer blocked on no reader is fine:
	// net.Pipe-less conn would error; instead assert enqueue never blocks and keeps latest).
	done := make(chan struct{})
	go func() {
		for i := 0; i < 200; i++ {
			msg := RollupDeltaMessage{Type: "rollup_delta", Seq: uint64(i + 1),
				Deltas: &DeltaBundle{Quota: s4FixturePlans()}}
			raw, _ := json.Marshal(msg)
			c.enqueue(raw, false)
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("enqueue blocked: slow consumer stalls the hub tick")
	}
	hub.removeTestClient(c)
	after := runtime.NumGoroutine()
	if after > before+2 {
		t.Fatalf("goroutine leak: before=%d after=%d", before, after)
	}
	if got := len(c.sendCh); got > clientSendQueueSize {
		t.Fatalf("queue exceeded bound %d: %d", clientSendQueueSize, got)
	}
}

func TestEdgesNeverSilentlyDropped(t *testing.T) {
	hub := NewDeltaHub(DeltaHubOptions{RollupWindow: time.Second})
	c := hub.newTestClient()
	// Fill queue + coalesced slot entirely with totals.
	for i := 0; i < clientSendQueueSize+4; i++ {
		raw, _ := json.Marshal(RollupDeltaMessage{Type: "rollup_delta", Seq: uint64(i + 1),
			Deltas: &DeltaBundle{Quota: s4FixturePlans()}})
		c.enqueue(raw, false)
	}
	edgeRaw, _ := json.Marshal(RollupDeltaMessage{Type: "rollup_delta", Seq: 999,
		Deltas: &DeltaBundle{Edges: &EdgesDelta{NewEdges: s4FixtureEdges(1), TotalEdges: 1}}})
	c.enqueue(edgeRaw, true)
	c.mu.Lock()
	needResync := c.needsResync
	c.mu.Unlock()
	hub.removeTestClient(c)
	if !needResync {
		t.Fatalf("edges that cannot be queued must mark client for resync, not drop silently")
	}
}

func TestPerClientSeqMonotonic(t *testing.T) {
	hub := NewDeltaHub(DeltaHubOptions{RollupWindow: time.Second})
	a := hub.newTestClient()
	b := hub.newTestClient()
	defer hub.removeTestClient(a)
	defer hub.removeTestClient(b)
	s1, s2 := a.nextSeq(), a.nextSeq()
	if s2 != s1+1 {
		t.Fatalf("client seq must be monotonic: %d then %d", s1, s2)
	}
	if b.nextSeq() != 1 {
		t.Fatalf("per-client seq must be independent per connection")
	}
}

func TestLegacyClientGetsFullSnapshotAndDeltas(t *testing.T) {
	snap := &FullSnapshot{
		Quota:       &CurrentQuotaResponse{Plans: s4FixturePlans()},
		Edges:       &EdgesResponse{TotalEdges: 1, Edges: s4FixtureEdges(1)},
		Sessions:    &quota.SessionsSummary{ByRole: map[string]quota.RoleSummary{"worker": {Turns: 1}}},
		Diagnostics: &DoctorReport{},
	}
	proj := projectFullSnapshot(snap, nil)
	if proj.Quota == nil || proj.Edges == nil || proj.Sessions == nil || proj.Diagnostics == nil {
		t.Fatalf("legacy snapshot must stay full: %+v", proj)
	}
	global := &DeltaBundle{Quota: s4FixturePlans(),
		Sessions: &SessionsDelta{ByRole: map[string]quota.RoleSummary{"worker": {Turns: 1}}}}
	dProj := projectDeltaBundle(global, nil)
	if len(dProj.Quota) != 2 || len(dProj.Sessions.ByRole) != 1 {
		t.Fatalf("legacy delta must stay full: %+v", dProj)
	}
}

// baselineFixtureBundle rebuilds the pre-S4 baseline fixture verbatim
// (2 plans, 50 snapshot edges / 10 delta edges, 3 repos, by_role):
// old wire sizes were snapshot=14161 bytes, rollup_delta=3968 bytes.
func baselineFixtureBundle() (*FullSnapshot, *DeltaBundle) {
	ts := time.Now().UTC().Format(time.RFC3339)
	plans := s4FixturePlans()
	edges := s4FixtureEdges(50)
	repos := []quota.RepoSummary{
		{Repo: "alpha", TotalTokens: 1000, Sessions: 3},
		{Repo: "beta", TotalTokens: 2000, Sessions: 3},
		{Repo: "gamma", TotalTokens: 3000, Sessions: 3},
	}
	snap := &FullSnapshot{
		Quota:       &CurrentQuotaResponse{Timestamp: ts, Plans: plans},
		Edges:       &EdgesResponse{TotalEdges: 50, FilteredCount: 50, Edges: edges},
		Sessions:    &quota.SessionsSummary{ByRole: map[string]quota.RoleSummary{"coordinator": {Turns: 5}, "worker": {Turns: 25}}, ByRepository: repos},
		Diagnostics: &DoctorReport{},
	}
	delta := &DeltaBundle{
		Edges:    &EdgesDelta{NewEdges: edges[:10], TotalEdges: 50, Active1PctSteps: 10},
		Quota:    plans,
		Sessions: &SessionsDelta{TotalSessions: 9, TotalTurns: 60, TotalTokens: 6000, ByRole: map[string]quota.RoleSummary{"coordinator": {Turns: 5}, "worker": {Turns: 25}}, UpdatedRepos: repos},
	}
	return snap, delta
}

func TestPayloadEfficiencyNote(t *testing.T) {
	snap, delta := baselineFixtureBundle()
	fullSnap, _ := json.Marshal(RollupDeltaMessage{Type: "snapshot", Seq: 1, Snapshot: snap})
	fullDelta, _ := json.Marshal(RollupDeltaMessage{Type: "rollup_delta", Seq: 2, Deltas: delta})
	sub, err := parseSubscribe([]byte(`{"type":"subscribe","sections":{"quota":{"plans":["openai-codex"]},"sessions":{"repos":["alpha"],"include_by_role":false}}}`))
	if err != nil {
		t.Fatalf("parseSubscribe: %v", err)
	}
	projDelta := projectDeltaBundle(delta, sub)
	projDeltaRaw, _ := json.Marshal(RollupDeltaMessage{Type: "rollup_delta", Seq: 2, Deltas: projDelta})
	projSnap := projectFullSnapshot(snap, sub)
	projSnapRaw, _ := json.Marshal(RollupDeltaMessage{Type: "snapshot", Seq: 1, Snapshot: projSnap})
	t.Logf("PAYLOAD full snapshot=%d projected snapshot=%d full delta=%d projected delta=%d",
		len(fullSnap), len(projSnapRaw), len(fullDelta), len(projDeltaRaw))
	if len(projDeltaRaw) >= len(fullDelta) {
		t.Fatalf("projected delta (%d) must be smaller than full delta (%d)", len(projDeltaRaw), len(fullDelta))
	}
}

func TestEdgeCursorTruncationReset(t *testing.T) {
	tmpDir := t.TempDir()
	edgesFile := filepath.Join(tmpDir, "quota_edges.jsonl")

	rec1 := quota.EdgeRecord{
		Plan: "openai-codex", FromPercent: 30, ToPercent: 31, DeltaPercent: 1.0,
		StartTime: time.Now().Add(-10 * time.Second), EndTime: time.Now(), DurationSecs: 10.0,
	}
	b1, _ := json.Marshal(rec1)
	if err := os.WriteFile(edgesFile, append(b1, '\n'), 0600); err != nil {
		t.Fatal(err)
	}

	reg, err := quota.NewRegistry(filepath.Join(tmpDir, "plans.json"))
	if err != nil {
		t.Fatal(err)
	}
	reg.SetDurableDir(tmpDir)
	prober := quota.NewDefaultProber(reg.WindowMinutes)
	sessionIdx, _ := quota.NewSessionCache(filepath.Join(tmpDir, "quota_session_cache.json"))
	tracker, err := quota.NewTracker(reg, prober, sessionIdx)
	if err != nil {
		t.Fatal(err)
	}

	hub := NewDeltaHub(DeltaHubOptions{
		Registry: reg, Prober: prober, Tracker: tracker,
		SessionCache: sessionIdx, DurableDir: tmpDir,
	})
	hub.InitBaseline(context.Background())

	// Simulate log rotation: replace with a shorter file (new identity, smaller size).
	rec2 := quota.EdgeRecord{
		Plan: "openai-codex", FromPercent: 31, ToPercent: 32, DeltaPercent: 1.0,
		StartTime: time.Now().Add(-5 * time.Second), EndTime: time.Now(), DurationSecs: 5.0,
	}
	b2, _ := json.Marshal(rec2)
	rotated := filepath.Join(tmpDir, "quota_edges.jsonl.new")
	if err := os.WriteFile(rotated, append(b2, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(rotated, edgesFile); err != nil {
		t.Fatal(err)
	}

	deltas := hub.computeDeltas(context.Background())
	if deltas == nil || deltas.Edges == nil {
		t.Fatalf("rotation must produce a delta (resync signal), not silent nil")
	}
	if !deltas.Edges.Resync {
		t.Fatalf("rotation must set resync=true, got %+v", deltas.Edges)
	}
	if len(deltas.Edges.NewEdges) != 1 || deltas.Edges.NewEdges[0].NewPercent != 32 {
		t.Fatalf("rotated file must be read from the start, got %+v", deltas.Edges.NewEdges)
	}
	raw, _ := json.Marshal(deltas.Edges)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	if m["resync"] != true {
		t.Fatalf("wire form must carry resync:true, got %v", m)
	}
}

// --- S4 fix-forward e2e: ServeWS handshake grace over the existing net.Pipe
// harness (mockHijacker). ---

// readHandshakeResponse consumes the 101 response headers on the client side.
func readHandshakeResponse(t *testing.T, r *bufio.Reader) {
	t.Helper()
	statusLine, err := r.ReadString('\n')
	if err != nil {
		t.Fatalf("failed to read status line: %v", err)
	}
	if !strings.Contains(statusLine, "101 Switching Protocols") {
		t.Fatalf("expected 101 Switching Protocols, got %q", statusLine)
	}
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			t.Fatalf("failed to read handshake header: %v", err)
		}
		if line == "\r\n" {
			return
		}
	}
}

// readServerFrame reads one server->client (unmasked) text frame.
func readServerFrame(t *testing.T, r *bufio.Reader) []byte {
	t.Helper()
	b0, err := r.ReadByte()
	if err != nil {
		t.Fatalf("read b0: %v", err)
	}
	if b0 != 0x81 {
		t.Fatalf("expected 0x81 (FIN + text), got 0x%02x", b0)
	}
	b1, err := r.ReadByte()
	if err != nil {
		t.Fatalf("read b1: %v", err)
	}
	length := int64(b1 & 0x7F)
	switch length {
	case 126:
		var ext uint16
		if err := binary.Read(r, binary.BigEndian, &ext); err != nil {
			t.Fatalf("read ext16: %v", err)
		}
		length = int64(ext)
	case 127:
		var ext uint64
		if err := binary.Read(r, binary.BigEndian, &ext); err != nil {
			t.Fatalf("read ext64: %v", err)
		}
		length = int64(ext)
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(r, payload); err != nil {
		t.Fatalf("read payload (%d bytes): %v", length, err)
	}
	return payload
}

// sendClientMessage writes one client->server unmasked text frame (the
// server accepts masked or unmasked payloads).
func sendClientMessage(t *testing.T, conn net.Conn, payload []byte) {
	t.Helper()
	var frame []byte
	if len(payload) <= 125 {
		frame = []byte{0x81, byte(len(payload))}
	} else {
		frame = []byte{0x81, 126, byte(len(payload) >> 8), byte(len(payload) & 0xFF)}
	}
	frame = append(frame, payload...)
	if _, err := conn.Write(frame); err != nil {
		t.Fatalf("client write: %v", err)
	}
}

// serveWSOnce runs ServeWS on the mock hijacker with upgrade headers.
func serveWSOnce(t *testing.T, mh *mockHijacker, hub *DeltaHub) chan struct{} {
	t.Helper()
	req := httptest.NewRequest("GET", "/api/v1/ws", nil)
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
	done := make(chan struct{})
	go func() {
		defer close(done)
		hub.ServeWS(mh, req)
	}()
	return done
}

// awaitServeWSClose closes the client conn and waits for ServeWS to return.
func awaitServeWSClose(t *testing.T, mh *mockHijacker, done chan struct{}) {
	t.Helper()
	_ = mh.clientConn.Close()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatalf("ServeWS did not return after client close")
	}
}

// TestLegacyGraceTimeoutGetsFullSnapshot: a net.Pipe client that never
// subscribes must still receive the FULL (unprojected) snapshot once the
// 250ms subscribe grace expires.
func TestLegacyGraceTimeoutGetsFullSnapshot(t *testing.T) {
	mh := newMockHijacker()
	defer mh.clientConn.Close()
	defer mh.serverConn.Close()
	hub := NewDeltaHub(DeltaHubOptions{RollupWindow: time.Second})
	done := serveWSOnce(t, mh, hub)

	reader := bufio.NewReader(mh.clientConn)
	readHandshakeResponse(t, reader)
	_ = mh.clientConn.SetReadDeadline(time.Now().Add(60 * time.Second))
	var msg RollupDeltaMessage
	if err := json.Unmarshal(readServerFrame(t, reader), &msg); err != nil {
		t.Fatalf("unmarshal snapshot: %v", err)
	}
	if msg.Type != "snapshot" || msg.Snapshot == nil {
		t.Fatalf("legacy client must get a snapshot after grace, got %+v", msg)
	}
	snap := msg.Snapshot
	if snap.Quota == nil || len(snap.Quota.Plans) == 0 {
		t.Fatalf("legacy snapshot must carry the full quota section")
	}
	if snap.Edges == nil {
		t.Fatalf("legacy snapshot must carry the edges section (unfiltered)")
	}
	if snap.Diagnostics == nil {
		t.Fatalf("legacy snapshot must carry the diagnostics section")
	}

	awaitServeWSClose(t, mh, done)
}

// TestPostGraceSubscribeResendsProjectedSnapshot: subscribing after the
// initial snapshot must re-send a snapshot projected per the new
// subscription (correcting the stale full view to filtered state).
func TestPostGraceSubscribeResendsProjectedSnapshot(t *testing.T) {
	mh := newMockHijacker()
	defer mh.clientConn.Close()
	defer mh.serverConn.Close()
	hub := NewDeltaHub(DeltaHubOptions{RollupWindow: time.Second})
	done := serveWSOnce(t, mh, hub)

	reader := bufio.NewReader(mh.clientConn)
	readHandshakeResponse(t, reader)
	_ = mh.clientConn.SetReadDeadline(time.Now().Add(60 * time.Second))
	var first RollupDeltaMessage
	if err := json.Unmarshal(readServerFrame(t, reader), &first); err != nil {
		t.Fatalf("unmarshal initial snapshot: %v", err)
	}
	if first.Type != "snapshot" || first.Snapshot == nil || first.Snapshot.Quota == nil {
		t.Fatalf("expected initial full snapshot, got %+v", first)
	}
	// Narrow to a single plan known present in the full snapshot.
	wantPlan := first.Snapshot.Quota.Plans[0].ID
	sendClientMessage(t, mh.clientConn, []byte(
		`{"type":"subscribe","sections":{"quota":{"plans":["`+wantPlan+`"]}}}`))

	var second RollupDeltaMessage
	if err := json.Unmarshal(readServerFrame(t, reader), &second); err != nil {
		t.Fatalf("unmarshal projected snapshot: %v", err)
	}
	if second.Type != "snapshot" || second.Snapshot == nil || second.Snapshot.Quota == nil {
		t.Fatalf("re-subscribe must re-send a snapshot, got %+v", second)
	}
	got := second.Snapshot.Quota.Plans
	if len(got) != 1 || got[0].ID != wantPlan {
		t.Fatalf("projected snapshot must carry only %q, got %+v", wantPlan, got)
	}
	if second.Snapshot.Edges != nil || second.Snapshot.Sessions != nil || second.Snapshot.Diagnostics != nil {
		t.Fatalf("unsubscribed sections must be omitted from the projected snapshot: %+v", second.Snapshot)
	}

	awaitServeWSClose(t, mh, done)
}

// TestResyncFlagPreservedWhenNoEdgesForClient: a tick that carries no edges
// for a client must NOT consume its pending resync flag; the flag must fire
// as resync:true on the next edges-bearing tick.
func TestResyncFlagPreservedWhenNoEdgesForClient(t *testing.T) {
	tmpDir := t.TempDir()
	reg, err := quota.NewRegistry(filepath.Join(tmpDir, "plans.json"))
	if err != nil {
		t.Fatal(err)
	}
	reg.SetDurableDir(tmpDir)
	hub := NewDeltaHub(DeltaHubOptions{Registry: reg, DurableDir: tmpDir, RollupWindow: time.Second})
	hub.InitBaseline(context.Background())

	sub, err := parseSubscribe([]byte(`{"type":"subscribe","sections":{"quota":{"plans":null},"edges":{"plan":"openai-codex"}}}`))
	if err != nil {
		t.Fatalf("parseSubscribe: %v", err)
	}
	c := hub.newTestClient()
	c.setSub(sub)
	hub.clientsMu.Lock()
	hub.clients[c] = struct{}{}
	hub.clientsMu.Unlock()
	defer func() {
		hub.clientsMu.Lock()
		delete(hub.clients, c)
		hub.clientsMu.Unlock()
		hub.removeTestClient(c)
	}()

	// Force a quota-only change: drop the quota baseline so every plan
	// reports (no edges file exists yet, so the tick is quota-only).
	hub.mu.Lock()
	hub.lastQuotaPlans = make(map[string]float64)
	hub.mu.Unlock()
	c.mu.Lock()
	c.needsResync = true
	c.mu.Unlock()

	hub.broadcastTick(context.Background())

	c.mu.Lock()
	stillPending := c.needsResync
	c.mu.Unlock()
	if !stillPending {
		t.Fatalf("resync flag must survive a tick with no edges for this client")
	}
	select {
	case payload := <-c.sendCh:
		var msg RollupDeltaMessage
		if err := json.Unmarshal(payload, &msg); err != nil {
			t.Fatalf("unmarshal quota delta: %v", err)
		}
		if msg.Type != "rollup_delta" || msg.Deltas == nil || len(msg.Deltas.Quota) == 0 {
			t.Fatalf("quota-only tick must still deliver the quota delta, got %+v", msg)
		}
		if msg.Deltas.Edges != nil {
			t.Fatalf("tick must be quota-only, got edges %+v", msg.Deltas.Edges)
		}
	default:
		t.Fatalf("quota-only tick must still deliver the quota delta")
	}

	// Append an edge: the pending flag must now surface as resync:true.
	rec := quota.EdgeRecord{
		Plan: "openai-codex", FromPercent: 31, ToPercent: 32, DeltaPercent: 1.0,
		StartTime: time.Now().Add(-5 * time.Second), EndTime: time.Now(), DurationSecs: 5.0,
	}
	recRaw, _ := json.Marshal(rec)
	if err := os.WriteFile(filepath.Join(tmpDir, "quota_edges.jsonl"), append(recRaw, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	hub.broadcastTick(context.Background())

	c.mu.Lock()
	pendingAfter := c.needsResync
	c.mu.Unlock()
	if pendingAfter {
		t.Fatalf("resync flag must be consumed once edges reach the client")
	}
	select {
	case payload := <-c.sendCh:
		var msg RollupDeltaMessage
		if err := json.Unmarshal(payload, &msg); err != nil {
			t.Fatalf("unmarshal edges delta: %v", err)
		}
		if msg.Deltas == nil || msg.Deltas.Edges == nil || !msg.Deltas.Edges.Resync {
			t.Fatalf("edges tick must carry resync:true, got %+v", msg)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("edges tick must deliver a delta")
	}
}
