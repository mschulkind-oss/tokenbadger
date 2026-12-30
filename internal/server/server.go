// Package server exposes a read-only, loopback-guarded snapshot and SSE API.
package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/activity"
	"github.com/mschulkind-oss/tokenbadger/internal/buildinfo"
	"github.com/mschulkind-oss/tokenbadger/internal/config"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/usagev1"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/wire"
	quota "github.com/mschulkind-oss/tokenbadger/internal/quota/activity"
	"github.com/mschulkind-oss/tokenbadger/internal/uistate"
)

const (
	maxClients          = 64
	maxTypedQueueEvents = 16
)

// Typed SSE event names emitted on GET /api/v1/events.
const (
	EventActivitySnapshot = "activity_snapshot"
	EventLedgerGeneration = "ledger_generation"
	EventQuotaUpdated     = "quota_updated"
	EventExploreUpdated   = "explore_updated"
)

type Frame struct {
	ID    uint64
	Event string
	JSON  []byte
}

type typedClient struct {
	mu     sync.Mutex
	order  []string
	byType map[string]Frame
	notify chan struct{}
}

func newTypedClient() *typedClient {
	return &typedClient{
		byType: make(map[string]Frame),
		notify: make(chan struct{}, 1),
	}
}

func (c *typedClient) enqueue(f Frame) {
	c.mu.Lock()
	if _, exists := c.byType[f.Event]; exists {
		c.byType[f.Event] = f
	} else {
		if len(c.order) >= maxTypedQueueEvents {
			evict := c.order[0]
			c.order = c.order[1:]
			delete(c.byType, evict)
		}
		c.order = append(c.order, f.Event)
		c.byType[f.Event] = f
	}
	c.mu.Unlock()
	select {
	case c.notify <- struct{}{}:
	default:
	}
}

func (c *typedClient) pop() (Frame, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.order) == 0 {
		return Frame{}, false
	}
	ev := c.order[0]
	c.order = c.order[1:]
	f := c.byType[ev]
	delete(c.byType, ev)
	return f, true
}

type Hub struct {
	mu           sync.Mutex
	lastID       uint64
	current      Frame
	clients      map[chan Frame]bool
	typedClients map[*typedClient]struct{}
}

func NewHub(snapshot activity.Snapshot) *Hub {
	h := &Hub{
		clients:      map[chan Frame]bool{},
		typedClients: map[*typedClient]struct{}{},
	}
	h.Publish(snapshot)
	return h
}
func (h *Hub) Publish(snapshot activity.Snapshot) {
	data, err := json.Marshal(snapshot)
	if err != nil {
		return
	}
	h.publishRaw(EventActivitySnapshot, data, true)
}

// PublishEvent broadcasts a typed SSE frame to all connected clients.
// If eventType is EventActivitySnapshot, it also updates Current().
func (h *Hub) PublishEvent(eventType string, payload any) {
	if eventType == "" {
		return
	}
	var data []byte
	switch v := payload.(type) {
	case []byte:
		data = compactSSEJSON(v)
	case json.RawMessage:
		data = compactSSEJSON(v)
	default:
		var err error
		data, err = json.Marshal(payload)
		if err != nil {
			return
		}
	}
	h.publishRaw(eventType, data, eventType == EventActivitySnapshot)
}

func compactSSEJSON(raw []byte) []byte {
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err == nil {
		return buf.Bytes()
	}
	cleaned := bytes.ReplaceAll(raw, []byte("\r"), nil)
	return bytes.ReplaceAll(cleaned, []byte("\n"), nil)
}

func (h *Hub) publishRaw(eventType string, data []byte, isSnapshot bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.lastID++
	f := Frame{ID: h.lastID, Event: eventType, JSON: data}
	if isSnapshot {
		h.current = f
	}
	for ch, typed := range h.clients {
		if !typed && !isSnapshot {
			continue
		}
		select {
		case ch <- f:
		default:
			select {
			case <-ch:
			default:
			}
			ch <- f
		}
	}
	for tc := range h.typedClients {
		tc.enqueue(f)
	}
}
func (h *Hub) Current() Frame { h.mu.Lock(); defer h.mu.Unlock(); return h.current }
func (h *Hub) subscribe() (chan Frame, Frame, bool) {
	return h.subscribeMode(false)
}
func (h *Hub) subscribeMode(typed bool) (chan Frame, Frame, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.clients)+len(h.typedClients) >= maxClients {
		return nil, Frame{}, false
	}
	ch := make(chan Frame, 1)
	h.clients[ch] = typed
	return ch, h.current, true
}
func (h *Hub) subscribeTyped() (*typedClient, Frame, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.clients)+len(h.typedClients) >= maxClients {
		return nil, Frame{}, false
	}
	tc := newTypedClient()
	h.typedClients[tc] = struct{}{}
	return tc, h.current, true
}
func (h *Hub) unsubscribe(ch chan Frame) { h.mu.Lock(); defer h.mu.Unlock(); delete(h.clients, ch) }
func (h *Hub) unsubscribeTyped(tc *typedClient) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.typedClients, tc)
}

// HasClients reports whether at least one SSE client is currently subscribed.
func (h *Hub) HasClients() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.clients)+len(h.typedClients) > 0
}

type Config struct {
	// Hosts are exact hostname:port authorities, never wildcard or suffix matches.
	Hosts        []string
	Origins      []string
	Assets       fs.FS
	PingInterval time.Duration
	// UsageSnapshot reads projected owned cache only; never starts filesystem or pricing jobs.
	UsageSnapshot func() []byte
	QuotaSnapshot func() []byte
	// ProcessSnapshot reports this process's own resource use; it reads no agent data.
	ProcessSnapshot func() []byte
	QuotaHistory    func() []byte
	Ledger          wire.Reader // nil answers 503 ledger-unavailable
	LedgerZone      string      // series zone when the request names none; "" keeps the parser default

	// Converged /api/v1/ options.
	Offline          bool
	Mode             string // "live" or "offline"; defaults from Offline when empty
	DefaultProfile   string
	Profiles         func() ([]config.ProfileInfo, error)
	Freshness        func() CapabilitiesFreshness
	TodayBrief       func(ctx context.Context, scope uistate.Scope) (*TodayBriefData, error)
	AnalyticsHandler http.Handler
	QueryTimeout     time.Duration // defaults to ledgerTimeout (5s) when <= 0
}

type handler struct {
	hub            *Hub
	config         Config
	hosts, origins map[string]bool
}

func Handler(hub *Hub, config Config) http.Handler {
	h := &handler{hub: hub, config: config, hosts: map[string]bool{}, origins: map[string]bool{}}
	if h.config.PingInterval <= 0 {
		h.config.PingInterval = 15 * time.Second
	}
	for _, host := range config.Hosts {
		h.hosts[strings.ToLower(host)] = true
	}
	for _, origin := range config.Origins {
		h.origins[strings.ToLower(origin)] = true
	}
	return h
}

// LocalAuthorities covers the backend and Vite development proxy without CORS.
func LocalAuthorities(port string, extraHosts []string) ([]string, []string) {
	hosts := []string{net.JoinHostPort("127.0.0.1", port), net.JoinHostPort("localhost", port), net.JoinHostPort("::1", port)}
	hosts = append(hosts, extraHosts...)
	origins := []string{}
	for _, host := range hosts {
		origins = append(origins, "http://"+host)
	}
	for _, host := range []string{"127.0.0.1:8311", "localhost:8311", "[::1]:8311"} {
		origins = append(origins, "http://"+host)
	}
	return hosts, origins
}

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; connect-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; script-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
	if !h.hosts[strings.ToLower(r.Host)] {
		safeError(w, 403, "host-denied")
		return
	}
	if origins := r.Header.Values("Origin"); len(origins) > 0 {
		if len(origins) != 1 {
			safeError(w, 403, "origin-denied")
			return
		}
		u, err := url.Parse(origins[0])
		if err != nil || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || !h.origins[strings.ToLower(origins[0])] {
			safeError(w, 403, "origin-denied")
			return
		}
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		safeError(w, 405, "method-not-allowed")
		return
	}
	switch r.URL.Path {
	case "/api/snapshot":
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(h.hub.Current().JSON)
	case "/api/usage":
		w.Header().Set("Content-Type", "application/json")
		if h.config.UsageSnapshot != nil {
			_, _ = w.Write(h.config.UsageSnapshot())
		} else {
			_ = json.NewEncoder(w).Encode(usagev1.Initial("live", "disabled"))
		}
	case "/api/process":
		w.Header().Set("Content-Type", "application/json")
		if h.config.ProcessSnapshot != nil {
			_, _ = w.Write(h.config.ProcessSnapshot())
		} else {
			_, _ = w.Write([]byte(`{"version":"process-v1","status":"disabled"}`))
		}
	case "/api/quota", "/api/quota/history":
		w.Header().Set("Content-Type", "application/json")
		read := h.config.QuotaSnapshot
		if r.URL.Path == "/api/quota/history" {
			read = h.config.QuotaHistory
		}
		if read != nil {
			_, _ = w.Write(read())
		} else {
			_ = json.NewEncoder(w).Encode(quota.Initial("live", "disabled"))
		}
	case "/api/health", "/healthz":
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(struct {
			Status string         `json:"status"`
			Build  buildinfo.Info `json:"build"`
		}{"ok", buildinfo.Read()})
	case "/api/events":
		h.eventsStream(w, r, false)
	default:
		if strings.HasPrefix(r.URL.Path, "/api/v1/") || r.URL.Path == "/api/v1" {
			h.v1(w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/ledger/") {
			h.ledger(w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/api" {
			safeError(w, 404, "not-found")
			return
		}
		h.spa(w, r)
	}
}
func safeError(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": code})
}
func (h *handler) eventsStream(w http.ResponseWriter, r *http.Request, typed bool) {
	if h.isOffline() {
		safeError(w, 503, "stream-unavailable")
		return
	}
	_, ok := w.(http.Flusher)
	if !ok {
		safeError(w, 503, "stream-unavailable")
		return
	}
	var (
		ch      chan Frame
		tc      *typedClient
		initial Frame
	)
	if typed {
		tc, initial, ok = h.hub.subscribeTyped()
		if !ok {
			safeError(w, 503, "stream-limit")
			return
		}
		defer h.hub.unsubscribeTyped(tc)
	} else {
		ch, initial, ok = h.hub.subscribeMode(false)
		if !ok {
			safeError(w, 503, "stream-limit")
			return
		}
		defer h.hub.unsubscribe(ch)
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	controller := http.NewResponseController(w)
	write := func(text string) bool {
		_ = controller.SetWriteDeadline(time.Now().Add(10 * time.Second))
		defer func() { _ = controller.SetWriteDeadline(time.Time{}) }()
		if _, err := fmt.Fprint(w, text); err != nil {
			return false
		}
		return controller.Flush() == nil
	}
	frame := func(f Frame) bool {
		eventName := "snapshot"
		if typed {
			eventName = f.Event
			if eventName == "" {
				eventName = EventActivitySnapshot
			}
		} else if f.Event != "" && f.Event != EventActivitySnapshot {
			return true
		}
		return write("id: " + strconv.FormatUint(f.ID, 10) + "\nevent: " + eventName + "\ndata: " + string(f.JSON) + "\n\n")
	}
	// Every connection (including Last-Event-ID reconnects) receives a full resnapshot.
	if !write("retry: 2000\n\n") || !frame(initial) {
		return
	}
	ticker := time.NewTicker(h.config.PingInterval)
	defer ticker.Stop()
	var notify <-chan struct{}
	if tc != nil {
		notify = tc.notify
	}
	for {
		select {
		case <-r.Context().Done():
			return
		case f := <-ch:
			if !frame(f) {
				return
			}
		case <-notify:
			for {
				f, has := tc.pop()
				if !has {
					break
				}
				if !frame(f) {
					return
				}
			}
		case <-ticker.C:
			if !write(": keepalive\n\n") {
				return
			}
		}
	}
}
func (h *handler) spa(w http.ResponseWriter, r *http.Request) {
	if strings.Contains(r.URL.Path, "\\") {
		safeError(w, 404, "not-found")
		return
	}
	for _, segment := range strings.Split(r.URL.Path, "/") {
		if segment == ".." || strings.HasPrefix(segment, ".") && segment != "" {
			safeError(w, 404, "not-found")
			return
		}
	}
	name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	if name == "" || name == "." {
		name = "index.html"
	}
	if h.config.Assets != nil {
		data, err := fs.ReadFile(h.config.Assets, name)
		if err != nil && path.Ext(name) == "" {
			name = "index.html"
			data, err = fs.ReadFile(h.config.Assets, name)
		}
		if err == nil {
			if name == "index.html" {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
			}
			http.ServeContent(w, r, name, time.Time{}, strings.NewReader(string(data)))
			return
		}
	}
	if name == "index.html" || path.Ext(name) == "" {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(503)
		_, _ = w.Write([]byte("Frontend not built. Use the Vite development server at http://127.0.0.1:8311, or build the frontend and rebuild this binary to embed web/dist. The read-only /api endpoints remain available.\n"))
		return
	}
	safeError(w, 404, "not-found")
}
