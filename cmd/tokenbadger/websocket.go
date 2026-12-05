package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/quota"
)

const (
	OpcodeContinuation = 0x0
	OpcodeText         = 0x1
	OpcodeBinary       = 0x2
	OpcodeClose        = 0x8
	OpcodePing         = 0x9
	OpcodePong         = 0xA

	wsMagicGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
)

// WSConn encapsulates an active WebSocket connection using RFC 6455.
type WSConn struct {
	conn    net.Conn
	bufrw   *bufio.ReadWriter
	writeMu sync.Mutex
	closed  atomic.Bool
}

// UpgradeHTTP upgrades an HTTP GET request to a WebSocket connection without external dependencies.
func UpgradeHTTP(w http.ResponseWriter, r *http.Request) (*WSConn, error) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method Not Allowed: WebSocket upgrade requires GET", http.StatusMethodNotAllowed)
		return nil, errors.New("method not allowed")
	}

	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		http.Error(w, "Bad Request: Missing or invalid Upgrade header", http.StatusBadRequest)
		return nil, errors.New("missing or invalid Upgrade header")
	}

	connHeader := strings.ToLower(r.Header.Get("Connection"))
	if !strings.Contains(connHeader, "upgrade") {
		http.Error(w, "Bad Request: Missing Connection: Upgrade header", http.StatusBadRequest)
		return nil, errors.New("missing Connection: Upgrade header")
	}

	key := r.Header.Get("Sec-WebSocket-Key")
	if key == "" {
		http.Error(w, "Bad Request: Missing Sec-WebSocket-Key", http.StatusBadRequest)
		return nil, errors.New("missing Sec-WebSocket-Key")
	}

	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "Server does not support hijacking", http.StatusInternalServerError)
		return nil, errors.New("server does not support hijacking")
	}

	conn, bufrw, err := hj.Hijack()
	if err != nil {
		return nil, fmt.Errorf("hijack connection: %w", err)
	}

	h := sha1.New()
	h.Write([]byte(key))
	h.Write([]byte(wsMagicGUID))
	acceptKey := base64.StdEncoding.EncodeToString(h.Sum(nil))

	var resp bytes.Buffer
	resp.WriteString("HTTP/1.1 101 Switching Protocols\r\n")
	resp.WriteString("Upgrade: websocket\r\n")
	resp.WriteString("Connection: Upgrade\r\n")
	resp.WriteString("Sec-WebSocket-Accept: " + acceptKey + "\r\n")
	resp.WriteString("\r\n")

	if _, err := bufrw.Write(resp.Bytes()); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if err := bufrw.Flush(); err != nil {
		_ = conn.Close()
		return nil, err
	}

	return &WSConn{
		conn:  conn,
		bufrw: bufrw,
	}, nil
}

// WriteTextMessage sends an unmasked RFC 6455 text frame to the client.
func (c *WSConn) WriteTextMessage(payload []byte) error {
	if c.closed.Load() {
		return errors.New("websocket connection closed")
	}

	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	var header []byte
	length := len(payload)
	if length <= 125 {
		header = []byte{0x81, byte(length)}
	} else if length <= 65535 {
		header = []byte{0x81, 126, byte(length >> 8), byte(length & 0xFF)}
	} else {
		header = make([]byte, 10)
		header[0] = 0x81
		header[1] = 127
		binary.BigEndian.PutUint64(header[2:], uint64(length))
	}

	if _, err := c.bufrw.Write(header); err != nil {
		return err
	}
	if length > 0 {
		if _, err := c.bufrw.Write(payload); err != nil {
			return err
		}
	}
	return c.bufrw.Flush()
}

// WritePing sends an RFC 6455 Ping frame.
func (c *WSConn) WritePing() error {
	if c.closed.Load() {
		return errors.New("websocket connection closed")
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if _, err := c.bufrw.Write([]byte{0x89, 0x00}); err != nil {
		return err
	}
	return c.bufrw.Flush()
}

// WritePong sends an RFC 6455 Pong frame in response to a client ping.
func (c *WSConn) WritePong(payload []byte) error {
	if c.closed.Load() {
		return errors.New("websocket connection closed")
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	var header []byte
	length := len(payload)
	if length <= 125 {
		header = []byte{0x8A, byte(length)}
	} else {
		header = []byte{0x8A, 126, byte(length >> 8), byte(length & 0xFF)}
	}
	if _, err := c.bufrw.Write(header); err != nil {
		return err
	}
	if length > 0 {
		if _, err := c.bufrw.Write(payload); err != nil {
			return err
		}
	}
	return c.bufrw.Flush()
}

// SetReadDeadline sets the read deadline on the underlying connection
// (used for the subscribe handshake grace period).
func (c *WSConn) SetReadDeadline(t time.Time) error {
	return c.conn.SetReadDeadline(t)
}

// SetWriteDeadline sets the write deadline on the underlying connection
// (used by the per-client writer for bounded delivery).
func (c *WSConn) SetWriteDeadline(t time.Time) error {
	return c.conn.SetWriteDeadline(t)
}

// ReadMessage reads the next frame from the client, handling masking and control frames.
func (c *WSConn) ReadMessage() (int, []byte, error) {
	if c.closed.Load() {
		return 0, nil, io.EOF
	}

	b0, err := c.bufrw.ReadByte()
	if err != nil {
		return 0, nil, err
	}
	b1, err := c.bufrw.ReadByte()
	if err != nil {
		return 0, nil, err
	}

	opcode := int(b0 & 0x0F)
	masked := (b1 & 0x80) != 0
	payloadLen := int64(b1 & 0x7F)

	if payloadLen == 126 {
		var ext uint16
		if err := binary.Read(c.bufrw, binary.BigEndian, &ext); err != nil {
			return 0, nil, err
		}
		payloadLen = int64(ext)
	} else if payloadLen == 127 {
		var ext uint64
		if err := binary.Read(c.bufrw, binary.BigEndian, &ext); err != nil {
			return 0, nil, err
		}
		payloadLen = int64(ext)
	}

	var maskKey [4]byte
	if masked {
		if _, err := io.ReadFull(c.bufrw, maskKey[:]); err != nil {
			return 0, nil, err
		}
	}

	payload := make([]byte, payloadLen)
	if payloadLen > 0 {
		if _, err := io.ReadFull(c.bufrw, payload); err != nil {
			return 0, nil, err
		}
		if masked {
			for i := int64(0); i < payloadLen; i++ {
				payload[i] ^= maskKey[i%4]
			}
		}
	}

	if opcode == OpcodeClose {
		_ = c.Close()
		return opcode, nil, io.EOF
	}
	if opcode == OpcodePing {
		_ = c.WritePong(payload)
		return opcode, payload, nil
	}

	return opcode, payload, nil
}

// Close closes the underlying network connection.
func (c *WSConn) Close() error {
	if c.closed.CompareAndSwap(false, true) {
		return c.conn.Close()
	}
	return nil
}

// RollupDeltaMessage is the root JSON structure pushed over WebSocket.
type RollupDeltaMessage struct {
	Type      string        `json:"type"` // "snapshot" | "rollup_delta" | "pong"
	Seq       uint64        `json:"seq"`  // monotonic per receiving connection (see wsClient.seq)
	Timestamp string        `json:"timestamp"`
	Deltas    *DeltaBundle  `json:"deltas,omitempty"`
	Snapshot  *FullSnapshot `json:"snapshot,omitempty"`
	Coalesced bool          `json:"coalesced,omitempty"` // true when bounded-queue overflow merged superseded totals
}

// DeltaBundle contains rolled-up incremental updates across all domains.
type DeltaBundle struct {
	Edges    *EdgesDelta      `json:"edges,omitempty"`
	Quota    []PlanStatusView `json:"quota,omitempty"`
	Sessions *SessionsDelta   `json:"sessions,omitempty"`
}

// EdgesDelta represents newly observed edge transitions and updated stats.
type EdgesDelta struct {
	NewEdges        []EdgeResponseItem `json:"new_edges"`
	TotalEdges      int                `json:"total_edges"`
	Active1PctSteps int                `json:"active_1pct_steps"`
	Truncated       bool               `json:"truncated,omitempty"`      // true when NewEdges hit the per-message cap
	ResumeEdgeID    int                `json:"resume_edge_id,omitempty"` // Index of last included edge; pass to request_snapshot to resume
	Resync          bool               `json:"resync,omitempty"`         // true after log rotation/truncation or queue overflow: refetch section
}

// SessionsDelta represents incremental changes to token volume and sessions.
type SessionsDelta struct {
	TotalSessions int                          `json:"total_sessions"`
	TotalTurns    int                          `json:"total_turns"`
	TotalTokens   int64                        `json:"total_tokens"`
	ActualCostUSD float64                      `json:"actual_cost_usd"`
	ShadowCostUSD float64                      `json:"shadow_cost_usd"`
	DeltaTurns    int                          `json:"delta_turns"`
	DeltaTokens   int64                        `json:"delta_tokens"`
	DeltaCostUSD  float64                      `json:"delta_cost_usd"`
	ByRole        map[string]quota.RoleSummary `json:"by_role,omitempty"`
	UpdatedRepos  []quota.RepoSummary          `json:"updated_repos,omitempty"`
}

// FullSnapshot represents the complete system state sent upon initial connection.
// Quota/Edges carry omitempty so section-scoped snapshots serialize only the
// requested section; the client merges partial snapshots by id (see app.js).
type FullSnapshot struct {
	Quota       *CurrentQuotaResponse  `json:"quota,omitempty"`
	Edges       *EdgesResponse         `json:"edges,omitempty"`
	Sessions    *quota.SessionsSummary `json:"sessions,omitempty"`
	Diagnostics *DoctorReport          `json:"diagnostics,omitempty"`
}

// S4 delivery bounds. OQ-2 rules count-based: maxEdgesPerMessage caps new_edges
// per message with truncated/resume_edge_id (simplest, measured below in the
// commit body); clientSendQueueSize bounds per-client memory; slow-client soak
// keeps the 500ms hub tick flat (see commit body).
const (
	maxEdgesPerMessage  = 100
	clientSendQueueSize = 8
	clientWriteTimeout  = 5 * time.Second
	wsHeartbeatInterval = 45 * time.Second
	// subscribeGracePeriod: the server waits this long for a subscribe as the
	// client's first message and projects the initial snapshot when one
	// arrives; otherwise it sends the legacy full snapshot. Deterministic and
	// below human perception; pure project* functions keep it testable.
	subscribeGracePeriod = 250 * time.Millisecond
)

// Subscribe envelope (C->S): {type:"subscribe", sections:{...}}.
// Absent subscribe = legacy behavior (all sections). When a subscribe IS
// present, only explicitly listed sections are delivered; within a section a
// null filter list means "all" (e.g. plans:null subscribes to every plan).
type QuotaSubscribe struct {
	Plans []string `json:"plans"`
}

type EdgesSubscribe struct {
	Plan     string `json:"plan,omitempty"`
	StepType string `json:"step_type,omitempty"`
	Since    string `json:"since,omitempty"`
	Limit    int    `json:"limit,omitempty"`
}

type SessionsSubscribe struct {
	Repos         []string `json:"repos"`
	IncludeByRole bool     `json:"include_by_role"`
}

type SubscribeSections struct {
	Quota    *QuotaSubscribe    `json:"quota"`
	Edges    *EdgesSubscribe    `json:"edges"`
	Sessions *SessionsSubscribe `json:"sessions"`
	Doctor   *bool              `json:"doctor"`
}

type SubscribeMessage struct {
	Type     string             `json:"type"`
	Sections *SubscribeSections `json:"sections"`
}

// SnapshotRequest (C->S): {type:"request_snapshot", section?:"quota|edges|sessions|doctor",
// resume_edge_id?:n}. Without section the full (subscription-projected) snapshot
// is answered; with section only that section is answered.
type SnapshotRequest struct {
	Type         string `json:"type"`
	Section      string `json:"section,omitempty"`
	ResumeEdgeID int    `json:"resume_edge_id,omitempty"`
}

// clientSubscription is the parsed per-connection filter state.
type clientSubscription struct {
	hasSub        bool
	quotaSet      bool
	quotaPlans    map[string]bool // nil = all plans
	edgesSet      bool
	edgePlan      string
	edgeStepType  string
	edgeSince     time.Time
	edgeLimit     int
	sessionsSet   bool
	sessionRepos  map[string]bool // nil = all repos
	includeByRole bool
	doctor        bool
}

// parseSubscribe parses a subscribe envelope; error on malformed input.
func parseSubscribe(payload []byte) (*clientSubscription, error) {
	var msg SubscribeMessage
	if err := json.Unmarshal(payload, &msg); err != nil {
		return nil, err
	}
	if msg.Type != "subscribe" || msg.Sections == nil {
		return nil, errors.New("not a subscribe envelope")
	}
	sub := &clientSubscription{hasSub: true}
	s := msg.Sections
	if s.Quota != nil {
		sub.quotaSet = true
		if s.Quota.Plans != nil {
			sub.quotaPlans = make(map[string]bool, len(s.Quota.Plans))
			for _, p := range s.Quota.Plans {
				sub.quotaPlans[quota.NormalizePlanID(p)] = true
			}
		}
	}
	if s.Edges != nil {
		sub.edgesSet = true
		sub.edgePlan = quota.NormalizePlanID(s.Edges.Plan)
		sub.edgeStepType = s.Edges.StepType
		sub.edgeLimit = s.Edges.Limit
		if s.Edges.Since != "" {
			if ts, err := time.Parse(time.RFC3339, s.Edges.Since); err == nil {
				sub.edgeSince = ts
			}
		}
	}
	if s.Sessions != nil {
		sub.sessionsSet = true
		sub.includeByRole = s.Sessions.IncludeByRole
		if s.Sessions.Repos != nil {
			sub.sessionRepos = make(map[string]bool, len(s.Sessions.Repos))
			for _, r := range s.Sessions.Repos {
				sub.sessionRepos[r] = true
			}
		}
	}
	if s.Doctor != nil {
		sub.doctor = *s.Doctor
	}
	return sub, nil
}

// edgeCap returns the effective per-message edge cap for a subscription.
func (s *clientSubscription) edgeCap() int {
	if s != nil && s.hasSub && s.edgeLimit > 0 && s.edgeLimit < maxEdgesPerMessage {
		return s.edgeLimit
	}
	return maxEdgesPerMessage
}

// matchEdge reports whether an edge item passes the subscription filter.
func (s *clientSubscription) matchEdge(e EdgeResponseItem) bool {
	if s == nil || !s.hasSub || !s.edgesSet {
		return true
	}
	if s.edgePlan != "" && e.Plan != s.edgePlan {
		return false
	}
	if s.edgeStepType != "" {
		want := s.edgeStepType
		// Accept both wire classifications ("calibrated_single_step") and the
		// REST filter vocabulary ("single_step").
		if want == "single_step" {
			want = "calibrated_single_step"
		}
		if e.StepClassification != want {
			return false
		}
	}
	if !s.edgeSince.IsZero() {
		if ts, err := time.Parse(time.RFC3339, e.Timestamp); err != nil || ts.Before(s.edgeSince) {
			return false
		}
	}
	return true
}

// projectEdgesDelta filters and caps an edges delta for one client.
// Returns nil when nothing may be sent (section unsubscribed, or filter
// removed every edge and no resync signal is pending).
func projectEdgesDelta(g *EdgesDelta, sub *clientSubscription) *EdgesDelta {
	if g == nil {
		return nil
	}
	if sub != nil && sub.hasSub && !sub.edgesSet {
		return nil
	}
	var items []EdgeResponseItem
	for _, e := range g.NewEdges {
		if sub == nil || sub.matchEdge(e) {
			items = append(items, e)
		}
	}
	if len(items) == 0 && !g.Resync {
		return nil
	}
	out := &EdgesDelta{
		NewEdges:        items,
		TotalEdges:      g.TotalEdges,
		Active1PctSteps: g.Active1PctSteps,
		Resync:          g.Resync,
	}
	if cap := subEdgeCap(sub); len(items) > cap {
		out.NewEdges = items[:cap]
		out.Truncated = true
		out.ResumeEdgeID = items[cap-1].Index
	}
	return out
}

func subEdgeCap(sub *clientSubscription) int {
	if sub != nil {
		return sub.edgeCap()
	}
	return maxEdgesPerMessage
}

// projectDeltaBundle projects a globally computed delta for one client.
// Legacy clients (sub==nil or unsubscribed) receive the bundle unchanged.
// Returns nil when the projection is empty and nothing should be sent.
func projectDeltaBundle(g *DeltaBundle, sub *clientSubscription) *DeltaBundle {
	if g == nil {
		return nil
	}
	if sub == nil || !sub.hasSub {
		return g
	}
	out := &DeltaBundle{}
	empty := true
	if g.Quota != nil && sub.quotaSet {
		if sub.quotaPlans == nil {
			if len(g.Quota) > 0 {
				out.Quota = g.Quota
				empty = false
			}
		} else {
			for _, p := range g.Quota {
				if sub.quotaPlans[p.ID] {
					out.Quota = append(out.Quota, p)
				}
			}
			if len(out.Quota) > 0 {
				empty = false
			}
		}
	}
	if e := projectEdgesDelta(g.Edges, sub); e != nil {
		out.Edges = e
		empty = false
	}
	if g.Sessions != nil && sub.sessionsSet {
		s := g.Sessions
		var repos []quota.RepoSummary
		if sub.sessionRepos == nil {
			repos = s.UpdatedRepos
		} else {
			for _, r := range s.UpdatedRepos {
				if sub.sessionRepos[r.Repo] {
					repos = append(repos, r)
				}
			}
		}
		// A repo-filtered subscription is only woken by matching repos;
		// totals for other repos must not wake it.
		if len(repos) > 0 {
			sess := &SessionsDelta{
				TotalSessions: s.TotalSessions,
				TotalTurns:    s.TotalTurns,
				TotalTokens:   s.TotalTokens,
				ActualCostUSD: s.ActualCostUSD,
				ShadowCostUSD: s.ShadowCostUSD,
				DeltaTurns:    s.DeltaTurns,
				DeltaTokens:   s.DeltaTokens,
				DeltaCostUSD:  s.DeltaCostUSD,
				UpdatedRepos:  repos,
			}
			if sub.includeByRole {
				sess.ByRole = s.ByRole
			}
			out.Sessions = sess
			empty = false
		}
	}
	if empty {
		return nil
	}
	return out
}

// projectFullSnapshot filters a full snapshot for one client.
// Legacy clients receive it unchanged.
func projectFullSnapshot(snap *FullSnapshot, sub *clientSubscription) *FullSnapshot {
	if snap == nil {
		return nil
	}
	if sub == nil || !sub.hasSub {
		return snap
	}
	out := &FullSnapshot{}
	if snap.Quota != nil && sub.quotaSet {
		if sub.quotaPlans == nil {
			out.Quota = snap.Quota
		} else {
			filtered := *snap.Quota
			filtered.Plans = nil
			for _, p := range snap.Quota.Plans {
				if sub.quotaPlans[p.ID] {
					filtered.Plans = append(filtered.Plans, p)
				}
			}
			out.Quota = &filtered
		}
	}
	if snap.Edges != nil && sub.edgesSet {
		filtered := *snap.Edges
		filtered.Edges = nil
		for _, e := range snap.Edges.Edges {
			if sub.matchEdge(e) {
				filtered.Edges = append(filtered.Edges, e)
			}
		}
		filtered.FilteredCount = len(filtered.Edges)
		out.Edges = &filtered
	}
	if snap.Sessions != nil && sub.sessionsSet {
		filtered := *snap.Sessions
		if sub.sessionRepos != nil {
			filtered.ByRepository = nil
			for _, r := range snap.Sessions.ByRepository {
				if sub.sessionRepos[r.Repo] {
					filtered.ByRepository = append(filtered.ByRepository, r)
				}
			}
		}
		if !sub.includeByRole {
			filtered.ByRole = nil
		}
		out.Sessions = &filtered
	}
	if snap.Diagnostics != nil && sub.doctor {
		out.Diagnostics = snap.Diagnostics
	}
	return out
}

// projectSectionSnapshot answers request_snapshot{section}: only that section.
func projectSectionSnapshot(snap *FullSnapshot, section string, sub *clientSubscription) *FullSnapshot {
	if snap == nil {
		return nil
	}
	proj := projectFullSnapshot(snap, sub)
	// An explicit section request wins over section omission in the stored
	// subscription, but the subscription's filter params (plans/repos/edge
	// filters) still apply.
	if sub != nil && sub.hasSub {
		proj = projectFullSnapshot(snap, forceSectionSub(sub, section))
	}
	out := &FullSnapshot{}
	switch section {
	case "quota":
		out.Quota = proj.Quota
	case "edges":
		out.Edges = proj.Edges
	case "sessions":
		out.Sessions = proj.Sessions
	case "doctor":
		out.Diagnostics = proj.Diagnostics
	default:
		return proj
	}
	return out
}

// forceSectionSub returns a copy of sub with the requested section enabled so
// explicit section snapshots are answered even when the section is unsubscribed.
func forceSectionSub(sub *clientSubscription, section string) *clientSubscription {
	cp := *sub
	switch section {
	case "quota":
		cp.quotaSet = true
	case "edges":
		cp.edgesSet = true
	case "sessions":
		cp.sessionsSet = true
	case "doctor":
		cp.doctor = true
	}
	return &cp
}

// DeltaHubOptions configures the delta streaming engine.
type DeltaHubOptions struct {
	Registry     *quota.Registry
	Prober       quota.Prober
	Tracker      *quota.Tracker
	SessionCache *quota.SessionCache
	DurableDir   string
	// EdgeAttributionPath is the derived edge attribution artifact read for
	// reconstructed provenance in section snapshots. Empty falls back to
	// <DurableDir>/edge_attribution.json.
	EdgeAttributionPath string
	// WatchIntervalSec is the daemon quota watch interval override for
	// liveness staleness (0 = registry config/default).
	WatchIntervalSec int
	RollupWindow     time.Duration // Interval to coalesce changes (default 500ms)
}

// wsClient is one subscribed connection: per-client seq, subscription, and a
// bounded send queue drained by exactly one writer goroutine.
type wsClient struct {
	conn *WSConn
	hub  *DeltaHub

	seq uint64 // per-connection monotonic seq (atomic)

	mu          sync.Mutex
	sub         *clientSubscription
	sendCh      chan []byte // bounded (clientSendQueueSize), drained by writeLoop
	pending     []byte      // latest coalescible payload waiting while sendCh is full
	needsResync bool        // edges arrived while queue full: resync instead of silent drop
	closed      bool
}

func (c *wsClient) nextSeq() uint64 {
	return atomic.AddUint64(&c.seq, 1)
}

func (c *wsClient) getSub() *clientSubscription {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sub
}

func (c *wsClient) setSub(sub *clientSubscription) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sub = sub
}

// consumeResync reports and clears the resync flag.
func (c *wsClient) consumeResync() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	r := c.needsResync
	c.needsResync = false
	return r
}

// enqueue queues a marshaled message without ever blocking the hub tick.
// Coalescible payloads (quota/sessions totals, snapshots, pong) keep only the
// latest while the queue is full; payloads carrying edges are never dropped
// silently — the client is marked for resync instead.
func (c *wsClient) enqueue(payload []byte, hasEdges bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	select {
	case c.sendCh <- payload:
		return
	default:
	}
	if hasEdges {
		c.needsResync = true
		return
	}
	c.pending = payload
}

// shutdown stops delivery; idempotent. Must hold no locks that writeLoop needs
// while closing: both enqueue and shutdown serialize on c.mu, so no send on a
// closed channel is possible.
func (c *wsClient) shutdown() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	c.closed = true
	close(c.sendCh)
	c.pending = nil
}

// writeLoop is the ONE writer goroutine per client. It applies the 5s write
// deadline per message and reaps the connection on failure.
func (c *wsClient) writeLoop() {
	for payload := range c.sendCh {
		if !c.writeOne(payload, false) {
			break
		}
		c.mu.Lock()
		pending := c.pending
		c.pending = nil
		c.mu.Unlock()
		if pending != nil {
			if !c.writeOne(pending, true) {
				break
			}
		}
	}
	c.hub.removeClient(c)
}

// writeOne sends a single frame; coalesced payloads get coalesced:true patched
// into the JSON envelope before sending.
func (c *wsClient) writeOne(payload []byte, coalesced bool) bool {
	if coalesced {
		payload = markCoalesced(payload)
	}
	_ = c.conn.SetWriteDeadline(time.Now().Add(clientWriteTimeout))
	if err := c.conn.WriteTextMessage(payload); err != nil {
		return false
	}
	return true
}

// markCoalesced patches coalesced:true into an already-marshaled message.
func markCoalesced(payload []byte) []byte {
	var m map[string]any
	if err := json.Unmarshal(payload, &m); err != nil {
		return payload
	}
	m["coalesced"] = true
	if out, err := json.Marshal(m); err == nil {
		return out
	}
	return payload
}

// DeltaHub manages client connections and delta calculation loops.
type DeltaHub struct {
	opts        DeltaHubOptions
	proberCache *ProberCache
	clients     map[*wsClient]struct{}
	clientsMu   sync.RWMutex
	// onFirstClient fires once on the empty->nonempty client transition.
	// Set once before serving; guarded by clientsMu.
	onFirstClient func()

	// Dev live-reload state (just dev): guarded by devMu, managed from
	// devlive.go. devBoot marks server start; devConnectReloadArmed allows
	// exactly one reload-on-connect per boot so a Go rebuild restarts the
	// browser once without trapping fresh page loads in a reload loop.
	devMu                 sync.Mutex
	devMode               bool
	devBoot               time.Time
	devConnectReloadArmed bool

	mu                 sync.Mutex
	lastEdgesSize      int64
	lastEdgeCount      int
	lastEdgesFile      os.FileInfo // identity cursor: rotation is a new file, not a size delta
	allEdgesCache      []*quota.EdgeRecord
	lastSessionMtime   int64
	lastSessionSize    int64
	lastSessionSummary *quota.SessionsSummary
	lastQuotaPlans     map[string]float64
	lastQuotaKnown     map[string]bool
	lastQuotaLiveness  map[string]string
}

// NewDeltaHub instantiates a delta calculation hub.
func NewDeltaHub(opts DeltaHubOptions) *DeltaHub {
	if opts.RollupWindow <= 0 {
		opts.RollupWindow = 500 * time.Millisecond
	}
	if opts.DurableDir == "" && opts.Registry != nil {
		opts.DurableDir = opts.Registry.DurableDir()
	}
	// Same single resolution the 'quota backfill' writer uses, so the hub never
	// computes its own default artifact path.
	opts.EdgeAttributionPath = resolveEdgeAttributionPath(opts.EdgeAttributionPath, nil, opts.DurableDir)
	return &DeltaHub{
		opts:              opts,
		proberCache:       &ProberCache{},
		clients:           make(map[*wsClient]struct{}),
		lastQuotaPlans:    make(map[string]float64),
		lastQuotaKnown:    make(map[string]bool),
		lastQuotaLiveness: make(map[string]string),
	}
}

// InitBaseline initializes baseline values for edges, sessions, and quota without emitting deltas.
func (h *DeltaHub) InitBaseline(ctx context.Context) {
	// Initialize edges baseline
	edgesFile := filepath.Join(h.opts.DurableDir, "quota_edges.jsonl")
	if h.opts.Tracker != nil && h.opts.Tracker.EdgesLogPath() != "" {
		edgesFile = h.opts.Tracker.EdgesLogPath()
	}
	if fi, err := os.Stat(edgesFile); err == nil {
		h.mu.Lock()
		h.lastEdgesSize = fi.Size()
		h.lastEdgesFile = fi
		if h.opts.Tracker != nil {
			if edges, err := h.opts.Tracker.ReadEdges(0, ""); err == nil {
				h.lastEdgeCount = len(edges)
				// Same historical reconstruction as the REST path so
				// live-pushed state labels pre-marker window rollovers.
				quota.MarkWindowRolls(edges)
				h.allEdgesCache = edges
			}
		}
		h.mu.Unlock()
	}

	// Initialize session cache baseline
	if h.opts.SessionCache != nil {
		cachePath := h.opts.SessionCache.CacheFilePath()
		if fi, err := os.Stat(cachePath); err == nil {
			h.mu.Lock()
			h.lastSessionMtime = fi.ModTime().UnixNano()
			h.lastSessionSize = fi.Size()
			h.lastSessionSummary = h.opts.SessionCache.Summarize(quota.QueryFilter{})
			h.mu.Unlock()
		}
	}

	// Initialize quota plans baseline
	if h.opts.Registry != nil {
		qResp := buildCurrentQuotaResponseWithInterval(ctx, h.opts.Registry, h.opts.Prober, h.opts.Tracker, h.proberCache, h.opts.WatchIntervalSec)
		h.mu.Lock()
		for _, p := range qResp.Plans {
			v := p.UsedPercent
			if p.CreditBalanceUSD != nil {
				v = *p.CreditBalanceUSD
			}
			h.lastQuotaPlans[p.ID] = v
			h.lastQuotaKnown[p.ID] = p.UsedPercentKnown
			h.lastQuotaLiveness[p.ID] = p.Liveness.Status
		}
		h.mu.Unlock()
	}
}

// Run executes the continuous delta calculation and chunk rollup broadcast loop.
func (h *DeltaHub) Run(ctx context.Context) {
	h.InitBaseline(ctx)

	ticker := time.NewTicker(h.opts.RollupWindow)
	defer ticker.Stop()

	// Heartbeat uses RFC 6455 ping frames (auto-answered by browsers); no JSON
	// ping is emitted. Legacy JSON pings from old clients are still answered
	// with pong in ServeWS.
	heartbeatTicker := time.NewTicker(wsHeartbeatInterval)
	defer heartbeatTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			h.CloseAll()
			return
		case <-ticker.C:
			h.broadcastTick(ctx)
		case <-heartbeatTicker.C:
			h.clientsMu.RLock()
			clients := make([]*wsClient, 0, len(h.clients))
			for c := range h.clients {
				clients = append(clients, c)
			}
			h.clientsMu.RUnlock()
			for _, c := range clients {
				_ = c.conn.WritePing()
			}
		}
	}
}

// broadcastTick computes the global delta once, then projects per client.
// Empty projections are skipped (no send); the tick never blocks on delivery.
func (h *DeltaHub) broadcastTick(ctx context.Context) {
	h.clientsMu.RLock()
	clients := make([]*wsClient, 0, len(h.clients))
	for c := range h.clients {
		clients = append(clients, c)
	}
	h.clientsMu.RUnlock()

	if len(clients) == 0 {
		return
	}

	global := h.computeDeltas(ctx)
	if global == nil {
		return
	}

	ts := time.Now().UTC().Format(time.RFC3339)
	for _, c := range clients {
		proj := projectDeltaBundle(global, c.getSub())
		if proj == nil {
			continue
		}
		// Only consume the pending resync when this tick actually carries
		// edges for this client; otherwise the flag stays set until an
		// edges-bearing tick delivers the resync signal.
		if proj.Edges != nil && c.consumeResync() {
			proj.Edges.Resync = true
		}
		msg := RollupDeltaMessage{
			Type:      "rollup_delta",
			Seq:       c.nextSeq(),
			Timestamp: ts,
			Deltas:    proj,
		}
		if data, err := json.Marshal(msg); err == nil {
			c.enqueue(data, proj.Edges != nil)
		}
	}
}

// computeDeltas inspects all underlying stores and rolls up non-empty changes.
func (h *DeltaHub) computeDeltas(ctx context.Context) *DeltaBundle {
	bundle := &DeltaBundle{}
	hasChanges := false

	// 1. Edge deltas
	edgesDelta := h.checkEdgeDeltas()
	if edgesDelta != nil {
		bundle.Edges = edgesDelta
		hasChanges = true
	}

	// 2. Quota deltas
	quotaDelta := h.checkQuotaDeltas(ctx)
	if len(quotaDelta) > 0 {
		bundle.Quota = quotaDelta
		hasChanges = true
	}

	// 3. Session cache deltas
	sessionsDelta := h.checkSessionDeltas()
	if sessionsDelta != nil {
		bundle.Sessions = sessionsDelta
		hasChanges = true
	}

	if !hasChanges {
		return nil
	}
	return bundle
}

// checkEdgeDeltas scans newly appended edge records from quota_edges.jsonl.
func (h *DeltaHub) checkEdgeDeltas() *EdgesDelta {
	edgesFile := filepath.Join(h.opts.DurableDir, "quota_edges.jsonl")
	if h.opts.Tracker != nil && h.opts.Tracker.EdgesLogPath() != "" {
		edgesFile = h.opts.Tracker.EdgesLogPath()
	}
	fi, err := os.Stat(edgesFile)
	if err != nil {
		return nil
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	// Identity-based cursor: rotation replaces the file (new identity) and
	// truncation shrinks it. Both reset the cursor and emit a resync signal —
	// never a silent miss. Size-only cursors cannot tell rotation apart.
	resync := false
	startOffset := h.lastEdgesSize
	if h.lastEdgesFile != nil && !os.SameFile(fi, h.lastEdgesFile) {
		resync = true
		startOffset = 0
		h.lastEdgeCount = 0
		h.allEdgesCache = nil
	} else if fi.Size() < h.lastEdgesSize {
		resync = true
		startOffset = 0
		h.lastEdgeCount = 0
		h.allEdgesCache = nil
	} else if fi.Size() == h.lastEdgesSize {
		return nil
	}

	f, err := os.Open(edgesFile)
	if err != nil {
		return nil
	}
	defer f.Close()

	if startOffset > 0 {
		if _, err := f.Seek(startOffset, io.SeekStart); err != nil {
			return nil
		}
	}

	// Live-pushed edges must carry the same reconstructed attribution join
	// as the REST/snapshot slices (buildEdgesResponse); formatEdgeItem alone
	// only sets observed provenance, so without this an edge the artifact
	// covers would be pushed as provenance "none" with no reconstructed
	// values, diverging from the snapshot the client already holds.
	attr := loadEdgeAttributionLookup(h.opts.EdgeAttributionPath)
	type pushedEdge struct {
		rec   *quota.EdgeRecord
		index int
	}
	var pushed []pushedEdge
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var rec quota.EdgeRecord
		if err := json.Unmarshal(line, &rec); err == nil {
			h.lastEdgeCount++
			pushed = append(pushed, pushedEdge{rec: &rec, index: h.lastEdgeCount})
			h.allEdgesCache = append([]*quota.EdgeRecord{&rec}, h.allEdgesCache...)
		}
	}

	// Normalize before formatting: a record-time window_roll marker can be a
	// false positive (the antigravity 0->12 row), and the REST path and the
	// baseline re-derive it. Formatting the raw record would push the stale
	// verdict to a client that already holds the re-derived one, so the
	// browser's twin ceiling walk would clear a ceiling Go never cleared.
	quota.MarkWindowRolls(h.allEdgesCache)
	var newItems []EdgeResponseItem
	for _, p := range pushed {
		item := formatEdgeItem(p.rec, p.index)
		applyReconstructed(&item, p.rec, attr)
		newItems = append(newItems, item)
	}

	h.lastEdgesSize = fi.Size()
	h.lastEdgesFile = fi
	if len(newItems) == 0 {
		if !resync {
			return nil
		}
		// Rotation/truncation to an empty file: still signal resync so
		// clients refetch instead of waiting on a cursor that moved.
		return &EdgesDelta{NewEdges: nil, TotalEdges: 0, Resync: true}
	}

	activeSteps := 0
	for _, e := range h.allEdgesCache {
		if quota.EdgeIsCalibratedStep(e) {
			activeSteps++
		}
	}

	return &EdgesDelta{
		NewEdges:        newItems,
		TotalEdges:      len(h.allEdgesCache),
		Active1PctSteps: activeSteps,
		Resync:          resync,
	}
}

// checkSessionDeltas compares session cache counters and rolls up changes.
func (h *DeltaHub) checkSessionDeltas() *SessionsDelta {
	if h.opts.SessionCache == nil {
		return nil
	}
	cachePath := h.opts.SessionCache.CacheFilePath()
	fi, err := os.Stat(cachePath)
	if err != nil {
		return nil
	}

	mtime := fi.ModTime().UnixNano()
	size := fi.Size()

	h.mu.Lock()
	defer h.mu.Unlock()

	if mtime == h.lastSessionMtime && size == h.lastSessionSize {
		return nil
	}

	_ = h.opts.SessionCache.Reload()
	currentSummary := h.opts.SessionCache.Summarize(quota.QueryFilter{})
	if currentSummary == nil {
		return nil
	}

	var deltaTurns int
	var deltaTokens int64
	var deltaCost float64
	var updatedRepos []quota.RepoSummary

	if h.lastSessionSummary != nil {
		deltaTurns = currentSummary.SummaryWindow.TotalTurns - h.lastSessionSummary.SummaryWindow.TotalTurns
		deltaTokens = currentSummary.SummaryWindow.TotalTokens - h.lastSessionSummary.SummaryWindow.TotalTokens
		deltaCost = currentSummary.SummaryWindow.ActualCostUSD - h.lastSessionSummary.SummaryWindow.ActualCostUSD

		oldRepoTokens := make(map[string]int64)
		for _, r := range h.lastSessionSummary.ByRepository {
			oldRepoTokens[r.Repo] = r.TotalTokens
		}
		for _, r := range currentSummary.ByRepository {
			if oldTok, ok := oldRepoTokens[r.Repo]; !ok || oldTok != r.TotalTokens {
				updatedRepos = append(updatedRepos, r)
			}
		}
	} else {
		deltaTurns = currentSummary.SummaryWindow.TotalTurns
		deltaTokens = currentSummary.SummaryWindow.TotalTokens
		deltaCost = currentSummary.SummaryWindow.ActualCostUSD
		updatedRepos = currentSummary.ByRepository
	}

	h.lastSessionSummary = currentSummary
	h.lastSessionMtime = mtime
	h.lastSessionSize = size

	return &SessionsDelta{
		TotalSessions: currentSummary.SummaryWindow.TotalSessions,
		TotalTurns:    currentSummary.SummaryWindow.TotalTurns,
		TotalTokens:   currentSummary.SummaryWindow.TotalTokens,
		ActualCostUSD: currentSummary.SummaryWindow.ActualCostUSD,
		ShadowCostUSD: currentSummary.SummaryWindow.ShadowListCostUSD,
		DeltaTurns:    deltaTurns,
		DeltaTokens:   deltaTokens,
		DeltaCostUSD:  deltaCost,
		ByRole:        currentSummary.ByRole,
		UpdatedRepos:  updatedRepos,
	}
}

// checkQuotaDeltas detects changes across active quota plan gauges.
func (h *DeltaHub) checkQuotaDeltas(ctx context.Context) []PlanStatusView {
	if h.opts.Registry == nil {
		return nil
	}

	currentResp := buildCurrentQuotaResponseWithInterval(ctx, h.opts.Registry, h.opts.Prober, h.opts.Tracker, h.proberCache, h.opts.WatchIntervalSec)

	h.mu.Lock()
	defer h.mu.Unlock()

	var changed []PlanStatusView
	for _, p := range currentResp.Plans {
		oldVal, exists := h.lastQuotaPlans[p.ID]
		curVal := p.UsedPercent
		if p.CreditBalanceUSD != nil {
			curVal = *p.CreditBalanceUSD
		}
		// A fresh->stale (or any) liveness crossing is a change even when
		// the gauge itself is unchanged, and so is a change in whether the
		// percent is a reading at all: a real 0.0% and a no-reading sentinel
		// carry the same number, so the value comparison alone would leave
		// an already-rendered live 0.0% card standing after the payload
		// stopped carrying a reading. UsedPercentKnown is the payload's own
		// flag, and a genuine 0% keeps it true, so this never fires on the
		// value being zero.
		if !exists || math.Abs(curVal-oldVal) > 0.001 || h.lastQuotaKnown[p.ID] != p.UsedPercentKnown || h.lastQuotaLiveness[p.ID] != p.Liveness.Status {
			changed = append(changed, p)
			h.lastQuotaPlans[p.ID] = curVal
			h.lastQuotaKnown[p.ID] = p.UsedPercentKnown
			h.lastQuotaLiveness[p.ID] = p.Liveness.Status
		}
	}

	return changed
}

// buildSnapshot compiles the complete full state response.
func (h *DeltaHub) buildSnapshot(ctx context.Context) *FullSnapshot {
	quotaResp := buildCurrentQuotaResponseWithInterval(ctx, h.opts.Registry, h.opts.Prober, h.opts.Tracker, h.proberCache, h.opts.WatchIntervalSec)
	edgesResp, _ := buildEdgesResponse(h.opts.Tracker, "", "", time.Time{}, 50, loadEdgeAttributionLookup(h.opts.EdgeAttributionPath))
	var sessionsSummary *quota.SessionsSummary
	if h.opts.SessionCache != nil {
		sessionsSummary = h.opts.SessionCache.Summarize(quota.QueryFilter{})
	}
	diagnostics := buildDoctorReport(false)
	return &FullSnapshot{
		Quota:       &quotaResp,
		Edges:       &edgesResp,
		Sessions:    sessionsSummary,
		Diagnostics: &diagnostics,
	}
}

// addClient registers a connection and starts its single writer goroutine.
// addClient registers a connection and starts its writer. The first
// client transition fires onFirstClient once (set before serving;
// used to wake idle snapshot caches).
func (h *DeltaHub) addClient(c *wsClient) {
	h.clientsMu.Lock()
	first := len(h.clients) == 0
	hook := h.onFirstClient
	h.clients[c] = struct{}{}
	h.clientsMu.Unlock()
	if first && hook != nil {
		go hook()
	}
	go c.writeLoop()
}

// removeClient unregisters a connection and stops its writer. Idempotent.
func (h *DeltaHub) removeClient(c *wsClient) {
	h.clientsMu.Lock()
	_, ok := h.clients[c]
	if ok {
		delete(h.clients, c)
	}
	h.clientsMu.Unlock()
	if ok {
		c.shutdown()
		_ = c.conn.Close()
	}
}

// newTestClient builds an unregistered client for unit tests (no writer
// started, so the queue fills and backpressure paths are observable).
func (h *DeltaHub) newTestClient() *wsClient {
	return &wsClient{hub: h, sendCh: make(chan []byte, clientSendQueueSize)}
}

// removeTestClient disposes a test client without a connection.
func (h *DeltaHub) removeTestClient(c *wsClient) {
	c.shutdown()
}

// sendTo marshals msg with the client's seq and enqueues it for delivery.
func (h *DeltaHub) sendTo(c *wsClient, msg RollupDeltaMessage, hasEdges bool) {
	msg.Seq = c.nextSeq()
	msg.Timestamp = time.Now().UTC().Format(time.RFC3339)
	if data, err := json.Marshal(msg); err == nil {
		c.enqueue(data, hasEdges)
	}
}

// buildSectionSnapshot builds a fresh snapshot answering only section,
// applying the subscription's filter params. resumeEdgeID>0 returns edges
// after that index (truncated/resume flow), capped per message.
func (h *DeltaHub) buildSectionSnapshot(ctx context.Context, section string, sub *clientSubscription, resumeEdgeID int) *FullSnapshot {
	switch section {
	case "quota":
		qResp := buildCurrentQuotaResponseWithInterval(ctx, h.opts.Registry, h.opts.Prober, h.opts.Tracker, h.proberCache, h.opts.WatchIntervalSec)
		snap := &FullSnapshot{Quota: &qResp}
		return projectSectionSnapshot(snap, section, allSub(sub))
	case "edges":
		plan, step := "", ""
		var since time.Time
		limit := 0
		if sub != nil && sub.hasSub {
			plan, step, since = sub.edgePlan, sub.edgeStepType, sub.edgeSince
			// Honor the subscription limit (0 = unlimited) so live state
			// matches the REST slice instead of clobbering it.
			limit = sub.edgeLimit
		}
		eResp, _ := buildEdgesResponse(h.opts.Tracker, plan, step, since, limit, loadEdgeAttributionLookup(h.opts.EdgeAttributionPath))
		items := eResp.Edges
		if resumeEdgeID > 0 {
			var kept []EdgeResponseItem
			for _, e := range items {
				if e.Index > resumeEdgeID {
					kept = append(kept, e)
				}
			}
			items = kept
		}
		eResp.Edges = items
		eResp.FilteredCount = len(items)
		return &FullSnapshot{Edges: &eResp}
	case "sessions":
		var summary *quota.SessionsSummary
		if h.opts.SessionCache != nil {
			summary = h.opts.SessionCache.Summarize(quota.QueryFilter{})
		}
		snap := &FullSnapshot{Sessions: summary}
		return projectSectionSnapshot(snap, section, allSub(sub))
	case "doctor":
		rep := buildDoctorReport(false)
		return &FullSnapshot{Diagnostics: &rep}
	default:
		return nil
	}
}

// allSub returns sub, or a blank subscribed value (no sections) when the
// client is legacy; callers layer forceSectionSub on top for explicit
// section requests.
func allSub(sub *clientSubscription) *clientSubscription {
	if sub != nil && sub.hasSub {
		return sub
	}
	return &clientSubscription{hasSub: true}
}

// ServeWS handles WebSocket upgrading and event pump.
//
// Handshake grace: the server waits up to subscribeGracePeriod for a
// subscribe as the client's first message; when one arrives the initial
// snapshot is projected per that subscription, otherwise the legacy full
// snapshot is sent so old clients keep working with zero changes.
func (h *DeltaHub) ServeWS(w http.ResponseWriter, r *http.Request) {
	ws, err := UpgradeHTTP(w, r)
	if err != nil {
		return
	}

	c := &wsClient{hub: h, conn: ws, sendCh: make(chan []byte, clientSendQueueSize)}
	h.addClient(c)
	defer h.removeClient(c)

	snapshotSent := false
	// Grace read for an immediate subscribe (projected initial snapshot).
	_ = ws.SetReadDeadline(time.Now().Add(subscribeGracePeriod))
	opcode, payload, err := ws.ReadMessage()
	_ = ws.SetReadDeadline(time.Time{})
	if err == nil && opcode == OpcodeText {
		switch clientMessageType(payload) {
		case "subscribe":
			if sub, perr := parseSubscribe(payload); perr == nil {
				c.setSub(sub)
			}
			h.sendSnapshot(r.Context(), c, "", 0)
			snapshotSent = true
		case "request_snapshot":
			var req SnapshotRequest
			_ = json.Unmarshal(payload, &req)
			h.sendSnapshot(r.Context(), c, req.Section, req.ResumeEdgeID)
			snapshotSent = true
		}
	}
	if !snapshotSent {
		h.sendSnapshot(r.Context(), c, "", 0)
	}

	// Dev live-reload (just dev): a client (re)connecting to a freshly
	// booted dev server reloads once so a Go rebuild's new bundle takes
	// effect. Armed once per boot to avoid fresh-load reload loops.
	h.maybeSendConnectReload(c)

	// Read loop (subscribe updates, section snapshots, legacy ping, disconnects).
	for {
		opcode, payload, err := ws.ReadMessage()
		if err != nil {
			break
		}
		if opcode != OpcodeText {
			continue
		}
		switch clientMessageType(payload) {
		case "subscribe":
			if sub, perr := parseSubscribe(payload); perr == nil {
				c.setSub(sub)
			}
			// Late subscribe (after the grace snapshot): re-send the snapshot
			// projected per the new subscription so the client is corrected
			// to filtered state instead of keeping the stale full view.
			h.sendSnapshot(context.Background(), c, "", 0)
		case "request_snapshot":
			var req SnapshotRequest
			if err := json.Unmarshal(payload, &req); err == nil {
				h.sendSnapshot(context.Background(), c, req.Section, req.ResumeEdgeID)
			}
		case "ping":
			// Legacy JSON heartbeat: still answered for old clients.
			h.sendTo(c, RollupDeltaMessage{Type: "pong"}, false)
		}
	}
}

// sendSnapshot answers with the full or section-scoped snapshot, projected
// per the client's subscription.
func (h *DeltaHub) sendSnapshot(ctx context.Context, c *wsClient, section string, resumeEdgeID int) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var snap *FullSnapshot
	if section == "" {
		snap = projectFullSnapshot(h.buildSnapshot(ctx), c.getSub())
		// Edges: answer from the subscription slice, not the fixed
		// newest-50, so live state never clobbers the REST table.
		if sub := c.getSub(); sub != nil && sub.hasSub && sub.edgesSet {
			if es := h.buildSectionSnapshot(ctx, "edges", sub, resumeEdgeID); es != nil && es.Edges != nil {
				snap.Edges = es.Edges
			}
		}
	} else {
		snap = h.buildSectionSnapshot(ctx, section, c.getSub(), resumeEdgeID)
	}
	if snap == nil {
		snap = &FullSnapshot{}
	}
	hasEdges := snap.Edges != nil && len(snap.Edges.Edges) > 0
	h.sendTo(c, RollupDeltaMessage{Type: "snapshot", Snapshot: snap}, hasEdges)
}

// clientMessageType sniffs the {type} field of a client text message.
func clientMessageType(payload []byte) string {
	var m struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(payload, &m); err != nil {
		return ""
	}
	return m.Type
}

// CloseAll closes all active client connections.
// BroadcastExploreUpdated notifies every connected client that a
// background snapshot refresh landed fresh evidence. Clients refetch
// their active evidence view; identical fingerprints skip the broadcast
// at the source, so this fires only on real change.
func (h *DeltaHub) BroadcastExploreUpdated() {
	payload, err := json.Marshal(map[string]string{"type": "explore_updated"})
	if err != nil {
		return
	}
	h.clientsMu.RLock()
	clients := make([]*wsClient, 0, len(h.clients))
	for c := range h.clients {
		clients = append(clients, c)
	}
	h.clientsMu.RUnlock()
	for _, c := range clients {
		c.enqueue(payload, false)
	}
}

// HasClients reports whether any WebSocket client is connected. The
// background snapshot warmer uses it to skip scans nobody will read.
func (h *DeltaHub) HasClients() bool {
	h.clientsMu.RLock()
	defer h.clientsMu.RUnlock()
	return len(h.clients) > 0
}

func (h *DeltaHub) CloseAll() {
	h.clientsMu.Lock()
	clients := make([]*wsClient, 0, len(h.clients))
	for c := range h.clients {
		delete(h.clients, c)
		clients = append(clients, c)
	}
	h.clientsMu.Unlock()
	for _, c := range clients {
		c.shutdown()
		_ = c.conn.Close()
	}
}
