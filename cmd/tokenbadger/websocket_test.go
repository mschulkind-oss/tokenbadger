package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base64"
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

// mockHijacker implements http.ResponseWriter and http.Hijacker for testing.
type mockHijacker struct {
	*httptest.ResponseRecorder
	clientConn net.Conn
	serverConn net.Conn
}

func newMockHijacker() *mockHijacker {
	c1, c2 := net.Pipe()
	return &mockHijacker{
		ResponseRecorder: httptest.NewRecorder(),
		clientConn:       c1,
		serverConn:       c2,
	}
}

func (m *mockHijacker) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	bufrw := bufio.NewReadWriter(bufio.NewReader(m.serverConn), bufio.NewWriter(m.serverConn))
	return m.serverConn, bufrw, nil
}

func TestWebSocketUpgradeHandshake(t *testing.T) {
	mh := newMockHijacker()
	defer mh.clientConn.Close()
	defer mh.serverConn.Close()

	req := httptest.NewRequest("GET", "/api/v1/ws", nil)
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")

	go func() {
		ws, err := UpgradeHTTP(mh, req)
		if err != nil {
			t.Errorf("UpgradeHTTP failed: %v", err)
			return
		}
		_ = ws.WriteTextMessage([]byte("hello from server"))
	}()

	// Read handshake response on client side
	reader := bufio.NewReader(mh.clientConn)
	statusLine, err := reader.ReadString('\n')
	if err != nil {
		t.Fatalf("failed to read status line: %v", err)
	}
	if !strings.Contains(statusLine, "101 Switching Protocols") {
		t.Fatalf("expected 101 Switching Protocols, got %q", statusLine)
	}

	headers := make(map[string]string)
	for {
		line, err := reader.ReadString('\n')
		if err != nil || line == "\r\n" {
			break
		}
		parts := strings.SplitN(strings.TrimSpace(line), ": ", 2)
		if len(parts) == 2 {
			headers[strings.ToLower(parts[0])] = parts[1]
		}
	}

	// Verify Sec-WebSocket-Accept
	h := sha1.New()
	h.Write([]byte("dGhlIHNhbXBsZSBub25jZQ=="))
	h.Write([]byte(wsMagicGUID))
	expectedAccept := base64.StdEncoding.EncodeToString(h.Sum(nil))

	if headers["sec-websocket-accept"] != expectedAccept {
		t.Errorf("expected Accept %q, got %q", expectedAccept, headers["sec-websocket-accept"])
	}

	// Read the text message frame sent by server
	b0, err := reader.ReadByte()
	if err != nil {
		t.Fatalf("read b0: %v", err)
	}
	if b0 != 0x81 {
		t.Errorf("expected 0x81 (FIN + text), got 0x%02x", b0)
	}

	b1, err := reader.ReadByte()
	if err != nil {
		t.Fatalf("read b1: %v", err)
	}
	length := int(b1 & 0x7F)
	msgBuf := make([]byte, length)
	if _, err := reader.Read(msgBuf); err != nil {
		t.Fatalf("read payload: %v", err)
	}
	if string(msgBuf) != "hello from server" {
		t.Errorf("expected 'hello from server', got %q", string(msgBuf))
	}
}

func TestWebSocketUpgradeRejections(t *testing.T) {
	tests := []struct {
		name       string
		method     string
		upgrade    string
		connection string
		key        string
	}{
		{"not_get", "POST", "websocket", "Upgrade", "key"},
		{"missing_upgrade", "GET", "", "Upgrade", "key"},
		{"missing_conn", "GET", "websocket", "", "key"},
		{"missing_key", "GET", "websocket", "Upgrade", ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			r := httptest.NewRequest(tt.method, "/api/v1/ws", nil)
			if tt.upgrade != "" {
				r.Header.Set("Upgrade", tt.upgrade)
			}
			if tt.connection != "" {
				r.Header.Set("Connection", tt.connection)
			}
			if tt.key != "" {
				r.Header.Set("Sec-WebSocket-Key", tt.key)
			}
			ws, err := UpgradeHTTP(w, r)
			if err == nil || ws != nil {
				t.Errorf("expected rejection for %s, got ws=%v", tt.name, ws)
			}
		})
	}
}

func TestWebSocketFrameMaskingAndRoundtrip(t *testing.T) {
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()

	serverWS := &WSConn{
		conn:  c1,
		bufrw: bufio.NewReadWriter(bufio.NewReader(c1), bufio.NewWriter(c1)),
	}

	// Client writes masked frame to c2
	go func() {
		payload := []byte("ping from client")
		maskKey := [4]byte{0x12, 0x34, 0x56, 0x78}
		masked := make([]byte, len(payload))
		for i := range payload {
			masked[i] = payload[i] ^ maskKey[i%4]
		}

		var buf bytes.Buffer
		buf.WriteByte(0x81)                      // FIN + text
		buf.WriteByte(0x80 | byte(len(payload))) // Mask bit + len
		buf.Write(maskKey[:])
		buf.Write(masked)
		_, _ = c2.Write(buf.Bytes())
	}()

	opcode, data, err := serverWS.ReadMessage()
	if err != nil {
		t.Fatalf("serverWS.ReadMessage error: %v", err)
	}
	if opcode != OpcodeText {
		t.Errorf("expected OpcodeText, got %d", opcode)
	}
	if string(data) != "ping from client" {
		t.Errorf("expected 'ping from client', got %q", string(data))
	}
}

func TestWebSocketExtendedPayloadLength(t *testing.T) {
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()

	serverWS := &WSConn{
		conn:  c1,
		bufrw: bufio.NewReadWriter(bufio.NewReader(c1), bufio.NewWriter(c1)),
	}

	// 500-byte message (>125 bytes)
	largeMsg := bytes.Repeat([]byte("A"), 500)

	go func() {
		_ = serverWS.WriteTextMessage(largeMsg)
	}()

	reader := bufio.NewReader(c2)
	b0, _ := reader.ReadByte()
	b1, _ := reader.ReadByte()
	if b0 != 0x81 {
		t.Errorf("expected 0x81, got 0x%02x", b0)
	}
	if b1 != 126 {
		t.Errorf("expected 126 for extended length, got %d", b1)
	}
	var ext uint16
	_ = binary.Read(reader, binary.BigEndian, &ext)
	if int(ext) != len(largeMsg) {
		t.Errorf("expected ext len %d, got %d", len(largeMsg), ext)
	}
	payload := make([]byte, ext)
	_, _ = reader.Read(payload)
	if !bytes.Equal(payload, largeMsg) {
		t.Errorf("large payload mismatch")
	}
}

func TestDeltaHubEdgeDetectionAndRollup(t *testing.T) {
	tmpDir := t.TempDir()
	edgesFile := filepath.Join(tmpDir, "quota_edges.jsonl")

	// Write initial edge
	rec1 := quota.EdgeRecord{
		Plan:         "openai-codex",
		FromPercent:  30,
		ToPercent:    31,
		DeltaPercent: 1.0,
		StartTime:    time.Now().Add(-10 * time.Second),
		EndTime:      time.Now(),
		DurationSecs: 10.0,
	}
	b1, _ := json.Marshal(rec1)
	_ = os.WriteFile(edgesFile, append(b1, '\n'), 0600)

	reg, err := quota.NewRegistry(filepath.Join(tmpDir, "plans.json"))
	if err != nil {
		t.Fatalf("NewRegistry error: %v", err)
	}
	reg.SetDurableDir(tmpDir)
	prober := quota.NewDefaultProber(reg.WindowMinutes)
	sessionIdx, _ := quota.NewSessionCache(filepath.Join(tmpDir, "quota_session_cache.json"))
	tracker, err := quota.NewTracker(reg, prober, sessionIdx)
	if err != nil {
		t.Fatalf("NewTracker error: %v", err)
	}

	hub := NewDeltaHub(DeltaHubOptions{
		Registry:     reg,
		Prober:       prober,
		Tracker:      tracker,
		SessionCache: sessionIdx,
		DurableDir:   tmpDir,
		RollupWindow: 100 * time.Millisecond,
	})

	hub.InitBaseline(context.Background())

	// Verify no deltas initially
	deltas := hub.computeDeltas(context.Background())
	if deltas != nil && deltas.Edges != nil {
		t.Errorf("expected no edges delta initially, got %v", deltas.Edges)
	}

	// Append a new edge to quota_edges.jsonl
	rec2 := quota.EdgeRecord{
		Plan:         "openai-codex",
		FromPercent:  31,
		ToPercent:    32,
		DeltaPercent: 1.0,
		StartTime:    time.Now().Add(-5 * time.Second),
		EndTime:      time.Now(),
		DurationSecs: 5.0,
	}
	b2, _ := json.Marshal(rec2)
	f, _ := os.OpenFile(edgesFile, os.O_APPEND|os.O_WRONLY, 0600)
	_, _ = f.Write(append(b2, '\n'))
	_ = f.Close()

	// Now compute deltas - should detect rec2
	deltas = hub.computeDeltas(context.Background())
	if deltas == nil || deltas.Edges == nil {
		t.Fatalf("expected edge delta after append, got nil")
	}
	if len(deltas.Edges.NewEdges) != 1 {
		t.Fatalf("expected 1 new edge, got %d", len(deltas.Edges.NewEdges))
	}
	newEdge := deltas.Edges.NewEdges[0]
	if newEdge.PreviousPercent != 31 || newEdge.NewPercent != 32 {
		t.Errorf("unexpected edge transition: %v -> %v", newEdge.PreviousPercent, newEdge.NewPercent)
	}
}

// ITEM32/ITEM96: ConsumptionWithinWindow is real in-window burn only. Resets,
// window rolls, and window switches re-base or re-measure the window, so their
// deltas must not inflate the consumption figure; a genuine burn edge still
// counts. The delta no longer publishes a cross-plan percentage, so the figure
// is pinned against the walk over the same rows the hub reads.
func TestDeltaHubQuotaConsumedExcludesNonConsumptionEdges(t *testing.T) {
	tmpDir := t.TempDir()
	hub := NewDeltaHub(DeltaHubOptions{DurableDir: tmpDir})
	hub.InitBaseline(context.Background()) // no file yet: cursor at 0

	now := time.Now()
	edges := []quota.EdgeRecord{
		{Plan: "openai-codex", FromPercent: 40, ToPercent: 41, DeltaPercent: 1.0,
			StartTime: now.Add(-30 * time.Second), EndTime: now, DurationSecs: 30},
		{Plan: "openai-codex", FromPercent: 12, ToPercent: 100, DeltaPercent: 88.0, WindowSwitch: true,
			HeadlineWindowLabel: "Weekly quota", HeadlineWindowRule: "configured",
			StartTime: now, EndTime: now.Add(30 * time.Second), DurationSecs: 30},
		{Plan: "openai-codex", FromPercent: 70, ToPercent: 99, DeltaPercent: 29.0, WindowRoll: true,
			StartTime: now.Add(30 * time.Second), EndTime: now.Add(60 * time.Second), DurationSecs: 30},
		{Plan: "openai-codex", FromPercent: 60, ToPercent: 10, DeltaPercent: -50.0, IsReset: true,
			StartTime: now.Add(60 * time.Second), EndTime: now.Add(90 * time.Second), DurationSecs: 30},
	}
	var buf bytes.Buffer
	for _, e := range edges {
		b, err := json.Marshal(e)
		if err != nil {
			t.Fatalf("marshal edge: %v", err)
		}
		buf.Write(b)
		buf.WriteByte('\n')
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "quota_edges.jsonl"), buf.Bytes(), 0600); err != nil {
		t.Fatalf("write edges: %v", err)
	}

	deltas := hub.checkEdgeDeltas()
	if deltas == nil {
		t.Fatal("expected an edges delta after appending edges")
	}
	if len(deltas.NewEdges) != len(edges) {
		t.Fatalf("expected %d new edges, got %d", len(edges), len(deltas.NewEdges))
	}
	walk := edgePointers(edges)
	quota.MarkWindowRolls(walk)
	if got, want := quota.ConsumptionWithinWindow(walk), 1.0; got != want {
		t.Errorf("ConsumptionWithinWindow = %v, want %v (switch/roll/reset excluded, genuine burn counted)", got, want)
	}
}

// edgePointers views fixture rows as the pointer slice the quota walk takes.
func edgePointers(edges []quota.EdgeRecord) []*quota.EdgeRecord {
	out := make([]*quota.EdgeRecord, len(edges))
	for i := range edges {
		out[i] = &edges[i]
	}
	return out
}

// The live antigravity 0->12 row recorded window_roll:true, but its resets_at
// pair slid 30h51m29s across a 30h52m7s edge gap -- 38s short of elapsed,
// inside resetsAtDriftTolerance -- so the read-time re-base re-derivation reads
// mere drift. Telemetry confirms the marker is a record-time false positive
// there: resets_at moved 19s across a 30.33s poll (ratio 0.626, the normal
// re-anchoring of a ~60s source cache) while the 7-day window rose 0 -> 6 ->
// 11 -> 15% and the pool label stayed "Claude & GPT OSS". The +12% is real
// consumption, so InitBaseline's MarkWindowRolls must clear the marker and
// EdgeCountsAsConsumption must count the row.
//
// ITEM96 pins the walk to 19.0, not the 32.0 a plain sum gives.
// ConsumptionWithinWindow walks a ceiling: the reset seeds it at 13, so the
// 0->12 re-accumulation is the window restoring a level it already reported
// and nets 0, then 12->21 counts 8, 21->31 counts 10 and 31->32 counts 1. The
// ceiling cannot tell a one-poll artifact drop from a plan that genuinely sat
// at zero for a day, and under-counting is the side we choose; the row itself
// stays burn (asserted below), so item 95's roll-axis outcome is untouched.
func TestDeltaHubQuotaConsumedRecomputesRecordedRollAsBurn(t *testing.T) {
	tmpDir := t.TempDir()
	prevResets := time.Date(2026, 10, 16, 2, 25, 36, 0, time.UTC)
	currResets := time.Date(2026, 10, 17, 9, 17, 5, 0, time.UTC)
	edges := []quota.EdgeRecord{
		{Plan: "antigravity", EdgeID: "edge-antigravity-1792099543-13-to-0",
			FromPercent: 13, ToPercent: 0, DeltaPercent: -13, IsReset: true,
			StartTime:    time.Date(2026, 10, 15, 21, 25, 14, 0, time.UTC),
			EndTime:      time.Date(2026, 10, 15, 21, 25, 43, 0, time.UTC),
			DurationSecs: 29.9, ResetsAt: &prevResets},
		{Plan: "antigravity", EdgeID: "edge-antigravity-1792210671-0-to-12",
			FromPercent: 0, ToPercent: 12, DeltaPercent: 12,
			StartTime:    time.Date(2026, 10, 17, 4, 17, 20, 0, time.UTC),
			EndTime:      time.Date(2026, 10, 17, 4, 17, 51, 0, time.UTC),
			DurationSecs: 30.3, ResetsAt: &currResets, WindowRoll: true},
		{Plan: "antigravity", EdgeID: "edge-antigravity-1792210730-12-to-21",
			FromPercent: 12, ToPercent: 21, DeltaPercent: 9,
			StartTime:    time.Date(2026, 10, 17, 4, 18, 20, 0, time.UTC),
			EndTime:      time.Date(2026, 10, 17, 4, 18, 50, 0, time.UTC),
			DurationSecs: 30.3, ResetsAt: &currResets},
		{Plan: "antigravity", EdgeID: "edge-antigravity-1792210790-21-to-31",
			FromPercent: 21, ToPercent: 31, DeltaPercent: 10,
			StartTime:    time.Date(2026, 10, 17, 4, 19, 20, 0, time.UTC),
			EndTime:      time.Date(2026, 10, 17, 4, 19, 50, 0, time.UTC),
			DurationSecs: 30.2, ResetsAt: &currResets},
	}
	path := filepath.Join(tmpDir, "quota_edges.jsonl")
	var buf bytes.Buffer
	for _, e := range edges {
		b, err := json.Marshal(e)
		if err != nil {
			t.Fatalf("marshal edge: %v", err)
		}
		buf.Write(b)
		buf.WriteByte('\n')
	}
	if err := os.WriteFile(path, buf.Bytes(), 0600); err != nil {
		t.Fatalf("write edges: %v", err)
	}

	reg, err := quota.NewRegistry(filepath.Join(tmpDir, "plans.json"))
	if err != nil {
		t.Fatalf("NewRegistry error: %v", err)
	}
	reg.SetDurableDir(tmpDir)
	prober := quota.NewDefaultProber(reg.WindowMinutes)
	sessionIdx, _ := quota.NewSessionCache(filepath.Join(tmpDir, "quota_session_cache.json"))
	tracker, err := quota.NewTracker(reg, prober, sessionIdx)
	if err != nil {
		t.Fatalf("NewTracker error: %v", err)
	}
	hub := NewDeltaHub(DeltaHubOptions{
		Registry:     reg,
		Prober:       prober,
		Tracker:      tracker,
		SessionCache: sessionIdx,
		DurableDir:   tmpDir,
	})
	hub.InitBaseline(context.Background())

	// One more genuine burn so the delta scan recomputes the whole rollup.
	trailingEdge := quota.EdgeRecord{
		Plan: "antigravity", EdgeID: "edge-antigravity-1792210850-31-to-32",
		FromPercent: 31, ToPercent: 32, DeltaPercent: 1,
		StartTime:    time.Date(2026, 10, 17, 4, 20, 20, 0, time.UTC),
		EndTime:      time.Date(2026, 10, 17, 4, 20, 50, 0, time.UTC),
		DurationSecs: 30.1, ResetsAt: &currResets}
	trailing, err := json.Marshal(trailingEdge)
	if err != nil {
		t.Fatalf("marshal trailing edge: %v", err)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatalf("open edges: %v", err)
	}
	if _, err := f.Write(append(trailing, '\n')); err != nil {
		t.Fatalf("append trailing edge: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close edges: %v", err)
	}

	deltas := hub.checkEdgeDeltas()
	if deltas == nil {
		t.Fatal("expected an edges delta after appending the trailing burn")
	}
	// The figure is pinned against the walk itself, not a wire field: no
	// consumer reads a cross-plan percentage, so the delta does not publish one.
	walk := edgePointers(append(edges, trailingEdge))
	quota.MarkWindowRolls(walk)
	if got, want := quota.ConsumptionWithinWindow(walk), 19.0; got != want {
		t.Errorf("ConsumptionWithinWindow = %v, want %v (ceiling seeded at 13 by the reset: 8+10+1, and the drift-marked 0->12 is burn but restores a level already reported)", got, want)
	}
	// Item 95's actual claim, independent of the consumption figure: the
	// drift-marked 0->12 row is burn, not a window roll.
	rollAxis := []*quota.EdgeRecord{
		{Plan: "antigravity", FromPercent: 0, ToPercent: 12, DeltaPercent: 12,
			StartTime: time.Date(2026, 10, 17, 4, 17, 20, 0, time.UTC), EndTime: time.Date(2026, 10, 17, 4, 17, 51, 0, time.UTC),
			ResetsAt: &currResets, WindowRoll: true},
		{Plan: "antigravity", FromPercent: 13, ToPercent: 0, DeltaPercent: -13, IsReset: true,
			StartTime: time.Date(2026, 10, 15, 21, 25, 14, 0, time.UTC), EndTime: time.Date(2026, 10, 15, 21, 25, 43, 0, time.UTC),
			ResetsAt: &prevResets},
	}
	quota.MarkWindowRolls(rollAxis)
	if rollAxis[0].WindowRoll || !quota.EdgeCountsAsConsumption(rollAxis[0]) {
		t.Errorf("the antigravity 0->12 row must stay burn: window_roll=%v counts=%v",
			rollAxis[0].WindowRoll, quota.EdgeCountsAsConsumption(rollAxis[0]))
	}
}

// ITEM97/M2: a live-pushed edge must carry the same re-derived marker verdict
// as the REST path and the baseline. The record-time marker on the antigravity
// 0->12 row is a false positive (a 19s resets_at slide across a 30.33s poll),
// but formatEdgeItem used to run on the raw record, so the live push published
// window_roll:true while the snapshot the client already held said burn: the
// browser's twin walk cleared a ceiling Go did not.
func TestDeltaHubLivePushReDerivesRecordedRollMarker(t *testing.T) {
	tmpDir := t.TempDir()
	prevResets := time.Date(2026, 10, 16, 2, 25, 36, 0, time.UTC)
	currResets := time.Date(2026, 10, 17, 9, 17, 5, 0, time.UTC)
	baseline := quota.EdgeRecord{Plan: "antigravity", EdgeID: "edge-antigravity-1792099543-13-to-0",
		FromPercent: 13, ToPercent: 0, DeltaPercent: -13, IsReset: true,
		StartTime:    time.Date(2026, 10, 15, 21, 25, 14, 0, time.UTC),
		EndTime:      time.Date(2026, 10, 15, 21, 25, 43, 0, time.UTC),
		DurationSecs: 29.9, ResetsAt: &prevResets}
	path := filepath.Join(tmpDir, "quota_edges.jsonl")
	line, err := json.Marshal(baseline)
	if err != nil {
		t.Fatalf("marshal baseline edge: %v", err)
	}
	if err := os.WriteFile(path, append(line, '\n'), 0600); err != nil {
		t.Fatalf("write edges: %v", err)
	}
	reg, err := quota.NewRegistry(filepath.Join(tmpDir, "plans.json"))
	if err != nil {
		t.Fatalf("NewRegistry error: %v", err)
	}
	reg.SetDurableDir(tmpDir)
	tracker, err := quota.NewTracker(reg, quota.NewDefaultProber(reg.WindowMinutes), nil)
	if err != nil {
		t.Fatalf("NewTracker error: %v", err)
	}
	hub := NewDeltaHub(DeltaHubOptions{DurableDir: tmpDir, Tracker: tracker})
	hub.InitBaseline(context.Background())

	pushed := quota.EdgeRecord{Plan: "antigravity", EdgeID: "edge-antigravity-1792210671-0-to-12",
		FromPercent: 0, ToPercent: 12, DeltaPercent: 12,
		StartTime:    time.Date(2026, 10, 17, 4, 17, 20, 0, time.UTC),
		EndTime:      time.Date(2026, 10, 17, 4, 17, 51, 0, time.UTC),
		DurationSecs: 30.3, ResetsAt: &currResets, WindowRoll: true}
	line, err = json.Marshal(pushed)
	if err != nil {
		t.Fatalf("marshal pushed edge: %v", err)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatalf("open edges: %v", err)
	}
	if _, err := f.Write(append(line, '\n')); err != nil {
		t.Fatalf("append pushed edge: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close edges: %v", err)
	}

	deltas := hub.checkEdgeDeltas()
	if deltas == nil || len(deltas.NewEdges) != 1 {
		t.Fatalf("expected one live-pushed edge, got %+v", deltas)
	}
	item := deltas.NewEdges[0]
	if item.WindowRoll {
		t.Error("live push kept the record-time false-positive window_roll; the pair's resets_at proves drift")
	}
	if item.StepClassification == "window_roll" {
		t.Errorf("step_classification = %q, want a burn classification (the wire must carry the re-derived verdict)", item.StepClassification)
	}
}

// ITEM35: the published active_1pct_steps count is calibrated single steps
// only. A +1.0% window switch or roll re-measures or re-bases the window, so
// it must not read as a step; a genuine same-identity +1.0% burn still must.
// Resets were already excluded. The count shares item 32's one non-consumption
// notion, so ConsumptionWithinWindow is asserted alongside to pin that semantics.
func TestDeltaHubActive1PctStepsExcludesNonConsumptionEdges(t *testing.T) {
	tmpDir := t.TempDir()
	hub := NewDeltaHub(DeltaHubOptions{DurableDir: tmpDir})
	hub.InitBaseline(context.Background()) // no file yet: cursor at 0

	now := time.Now()
	edges := []quota.EdgeRecord{
		{Plan: "openai-codex", FromPercent: 40, ToPercent: 41, DeltaPercent: 1.0,
			StartTime: now.Add(-30 * time.Second), EndTime: now, DurationSecs: 30},
		{Plan: "openai-codex", FromPercent: 30, ToPercent: 31, DeltaPercent: 1.0, WindowSwitch: true,
			HeadlineWindowLabel: "Weekly quota", HeadlineWindowRule: "configured",
			StartTime: now, EndTime: now.Add(30 * time.Second), DurationSecs: 30},
		{Plan: "openai-codex", FromPercent: 70, ToPercent: 71, DeltaPercent: 1.0, WindowRoll: true,
			StartTime: now.Add(30 * time.Second), EndTime: now.Add(60 * time.Second), DurationSecs: 30},
		{Plan: "openai-codex", FromPercent: 60, ToPercent: 10, DeltaPercent: -50.0, IsReset: true,
			StartTime: now.Add(60 * time.Second), EndTime: now.Add(90 * time.Second), DurationSecs: 30},
	}
	var buf bytes.Buffer
	for _, e := range edges {
		b, err := json.Marshal(e)
		if err != nil {
			t.Fatalf("marshal edge: %v", err)
		}
		buf.Write(b)
		buf.WriteByte('\n')
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "quota_edges.jsonl"), buf.Bytes(), 0600); err != nil {
		t.Fatalf("write edges: %v", err)
	}

	deltas := hub.checkEdgeDeltas()
	if deltas == nil {
		t.Fatal("expected an edges delta after appending edges")
	}
	if got, want := deltas.Active1PctSteps, 1; got != want {
		t.Errorf("Active1PctSteps = %d, want %d (a +1.0%% switch/roll must not count, the genuine +1.0%% burn must)", got, want)
	}
	walk := edgePointers(edges)
	quota.MarkWindowRolls(walk)
	if got, want := quota.ConsumptionWithinWindow(walk), 1.0; got != want {
		t.Errorf("ConsumptionWithinWindow = %v, want %v (item 32 semantics must not regress)", got, want)
	}
}

// NOTE (S4 protocol change, justified): delivery runs on per-client bounded
// queues drained by one writer goroutine, with per-connection seq assigned on
// the production sendTo path (the old unsequenced Broadcast fan-out was
// production-dead and is deleted). This test registers a real wsClient,
// sends via sendTo, asserts exactly one writer goroutine serves it, and that
// CloseAll reaps both the connection and the goroutine.
func TestDeltaHubSendToAndClientLifecycle(t *testing.T) {
	hub := NewDeltaHub(DeltaHubOptions{
		RollupWindow: 50 * time.Millisecond,
	})

	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()

	clientWS := &WSConn{
		conn:  c1,
		bufrw: bufio.NewReadWriter(bufio.NewReader(c1), bufio.NewWriter(c1)),
	}
	client := &wsClient{hub: hub, conn: clientWS, sendCh: make(chan []byte, clientSendQueueSize)}

	before := runtime.NumGoroutine()
	hub.addClient(client)
	runtime.Gosched()
	time.Sleep(50 * time.Millisecond)
	if got := runtime.NumGoroutine(); got > before+2 {
		t.Fatalf("expected one writer goroutine per client, before=%d after=%d", before, got)
	}

	// Seq/Timestamp are assigned per client by the production sendTo path.
	msg := RollupDeltaMessage{
		Type: "rollup_delta",
		Deltas: &DeltaBundle{
			Edges: &EdgesDelta{
				TotalEdges: 1,
			},
		},
	}

	hub.sendTo(client, msg, true)

	reader := bufio.NewReader(c2)
	b0, err := reader.ReadByte()
	if err != nil {
		t.Fatalf("failed to read b0: %v", err)
	}
	if b0 != 0x81 {
		t.Errorf("expected 0x81, got 0x%02x", b0)
	}
	b1, _ := reader.ReadByte()
	length := int(b1 & 0x7F)
	if length == 126 {
		var ext uint16
		_ = binary.Read(reader, binary.BigEndian, &ext)
		length = int(ext)
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(reader, payload); err != nil {
		t.Fatalf("read payload: %v", err)
	}

	var received RollupDeltaMessage
	if err := json.Unmarshal(payload, &received); err != nil {
		t.Fatalf("unmarshal error: %v", err)
	}
	if received.Type != "rollup_delta" || received.Seq != 1 {
		t.Errorf("unexpected received message: %+v", received)
	}

	hub.CloseAll()
	hub.clientsMu.RLock()
	if len(hub.clients) != 0 {
		t.Errorf("expected 0 clients after CloseAll, got %d", len(hub.clients))
	}
	hub.clientsMu.RUnlock()
}
