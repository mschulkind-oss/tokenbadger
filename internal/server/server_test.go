package server

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/activity"
)

func testHandler() (http.Handler, *Hub) {
	hub := NewHub(activity.Empty(time.Now()))
	hosts, origins := LocalAuthorities("8310", nil)
	return Handler(hub, Config{Hosts: hosts, Origins: origins, Assets: fstest.MapFS{"index.html": {Data: []byte("<!doctype html><title>Activity</title>")}, "assets/app.js": {Data: []byte("console.log('activity')")}}, PingInterval: 10 * time.Millisecond}), hub
}
func request(h http.Handler, method, target, host, origin string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, nil)
	r.Host = host
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}
func TestGETSnapshotHealthAndReadOnly(t *testing.T) {
	h, _ := testHandler()
	w := request(h, "GET", "http://localhost:8310/api/snapshot", "localhost:8310", "")
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal(w.Code, w.Header())
	}
	var s activity.Snapshot
	if json.Unmarshal(w.Body.Bytes(), &s) != nil || s.Workspaces == nil || s.Diagnostics == nil || s.Mode != "live" {
		t.Fatal(w.Body.String())
	}
	if w := request(h, "GET", "http://localhost:8310/api/health", "localhost:8310", ""); w.Code != 200 || !strings.HasPrefix(w.Body.String(), `{"status":"ok","build":{"revision":"`) || !strings.Contains(w.Body.String(), `"modified":`) {
		t.Fatal(w)
	}
	for _, method := range []string{"HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"} {
		for _, target := range []string{"/api/snapshot", "/api/events", "/api/health", "/"} {
			w := request(h, method, "http://localhost:8310"+target, "localhost:8310", "")
			if w.Code != 405 || w.Header().Get("Allow") != "GET" {
				t.Fatal(method, target, w.Code)
			}
		}
	}
	if w := request(h, "GET", "http://localhost:8310/api/control", "localhost:8310", ""); w.Code != 404 {
		t.Fatal("API fell through to SPA")
	}
}
func TestHostOriginRebindingSecurity(t *testing.T) {
	h, _ := testHandler()
	for _, host := range []string{"evil.test:8310", "localhost.evil:8310", "localhost", "localhost:8311", "127.0.0.1:1234", "user@localhost:8310", "", "0.0.0.0:8310"} {
		w := request(h, "GET", "http://localhost:8310/api/snapshot", host, "")
		if w.Code != 403 || strings.Contains(w.Body.String(), host) && host != "" {
			t.Fatal("host not safely denied", host, w.Code, w.Body.String())
		}
	}
	for _, origin := range []string{"http://evil.test", "http://localhost:8310.evil.test", "null", "http://user@localhost:8310", "http://localhost:8310/", "http://localhost:8310?q=private", "https://localhost:8310", "http://localhost:8310,http://evil.test"} {
		w := request(h, "GET", "http://localhost:8310/api/snapshot", "localhost:8310", origin)
		if w.Code != 403 || w.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Fatal(origin, w.Code)
		}
	}
	for _, host := range []string{"localhost:8310", "127.0.0.1:8310", "[::1]:8310"} {
		for _, origin := range []string{"", "http://localhost:8310", "http://localhost:8311", "http://127.0.0.1:8311"} {
			if w := request(h, "GET", "http://localhost:8310/api/snapshot", host, origin); w.Code != 200 {
				t.Fatal(host, origin, w.Code)
			}
		}
	}
	r := httptest.NewRequest("GET", "http://localhost:8310/api/snapshot", nil)
	r.Header.Add("Origin", "http://localhost:8310")
	r.Header.Add("Origin", "http://evil.test")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatal("multiple origins accepted")
	}
}
func TestEmbeddedSPAAndDevelopmentFallback(t *testing.T) {
	h, _ := testHandler()
	for _, target := range []string{"/", "/workspace/synthetic"} {
		w := request(h, "GET", "http://localhost:8310"+target, "localhost:8310", "")
		if w.Code != 200 || !strings.Contains(w.Body.String(), "<title>Activity") {
			t.Fatal(target, w.Code, w.Body.String())
		}
	}
	if w := request(h, "GET", "http://localhost:8310/assets/app.js", "localhost:8310", ""); w.Code != 200 || !strings.Contains(w.Header().Get("Content-Type"), "javascript") {
		t.Fatal(w)
	}
	for _, target := range []string{"/.keep", "/../private", "/%2e%2e/private", "/assets/missing.js", "/assets\\private"} {
		if w := request(h, "GET", "http://localhost:8310"+target, "localhost:8310", ""); w.Code != 404 {
			t.Fatal(target, w.Code)
		}
	}
	h = Handler(NewHub(activity.Empty(time.Now())), Config{Hosts: []string{"localhost:8310"}})
	w := request(h, "GET", "http://localhost:8310/", "localhost:8310", "")
	if w.Code != 503 || !strings.Contains(w.Body.String(), "8311") {
		t.Fatal("missing actionable dev fallback")
	}
}
func startHTTP(t *testing.T) (*httptest.Server, *Hub) {
	t.Helper()
	h, hub := testHandler()
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return ts, hub
}
func connect(t *testing.T, ts *httptest.Server, lastID string) *http.Response {
	t.Helper()
	r, err := http.NewRequest("GET", ts.URL+"/api/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	r.Host = "localhost:8310"
	r.Header.Set("Last-Event-ID", lastID)
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatal(resp.StatusCode)
	}
	return resp
}
func readFrame(t *testing.T, r *bufio.Reader) (string, string) {
	t.Helper()
	var id string
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(line, "id: ") {
			id = strings.TrimSpace(strings.TrimPrefix(line, "id: "))
		}
		if strings.HasPrefix(line, "data: ") {
			return id, strings.TrimSpace(strings.TrimPrefix(line, "data: "))
		}
	}
}
func waitClients(t *testing.T, hub *Hub, want int) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for {
		hub.mu.Lock()
		n := len(hub.clients)
		hub.mu.Unlock()
		if n == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("client cleanup: %d, want %d", n, want)
		}
		time.Sleep(time.Millisecond)
	}
}
func TestSSEInitialUpdatesReconnectAndCleanup(t *testing.T) {
	ts, hub := startHTTP(t)
	resp := connect(t, ts, "")
	reader := bufio.NewReader(resp.Body)
	id, body := readFrame(t, reader)
	initial := hub.Current()
	if id != "1" || body != string(initial.JSON) {
		t.Fatal("initial full snapshot mismatch")
	}
	changed := activity.Demo(time.Now())
	hub.Publish(changed)
	nextID, next := readFrame(t, reader)
	if nextID != "2" || next != string(hub.Current().JSON) {
		t.Fatal("update mismatch")
	}
	_ = resp.Body.Close()
	waitClients(t, hub, 0)
	resp = connect(t, ts, "1")
	defer resp.Body.Close()
	reconnectID, reconnect := readFrame(t, bufio.NewReader(resp.Body))
	if reconnectID != "2" || reconnect != next {
		t.Fatal("reconnect must resnapshot latest, not replay stale data")
	}
	_ = resp.Body.Close()
	waitClients(t, hub, 0)
}
func TestSSEKeepaliveAndSlowSubscriberBound(t *testing.T) {
	ts, hub := startHTTP(t)
	resp := connect(t, ts, "")
	reader := bufio.NewReader(resp.Body)
	_, _ = readFrame(t, reader)
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if line == ": keepalive\n" {
			break
		}
	}
	_ = resp.Body.Close()
	waitClients(t, hub, 0)
	ch, _, ok := hub.subscribe()
	if !ok {
		t.Fatal("subscribe")
	}
	defer hub.unsubscribe(ch)
	for range 100 {
		hub.Publish(activity.Empty(time.Now()))
	}
	if len(ch) != 1 {
		t.Fatal("unbounded slow subscriber queue")
	}
	frame := <-ch
	if frame.ID != 101 {
		t.Fatal("did not coalesce latest", frame.ID)
	}
	channels := []chan Frame{ch}
	for len(channels) < maxClients {
		c, _, ok := hub.subscribe()
		if !ok {
			t.Fatal("early limit")
		}
		channels = append(channels, c)
		defer hub.unsubscribe(c)
	}
	if _, _, ok := hub.subscribe(); ok {
		t.Fatal("unbounded client count")
	}
	w := request(Handler(hub, Config{Hosts: []string{"localhost:8310"}}), "GET", "http://localhost:8310/api/events", "localhost:8310", "")
	if w.Code != 503 || !strings.Contains(w.Body.String(), "stream-limit") {
		t.Fatal(w.Code)
	}
}
func TestConcurrentSnapshotPublish(t *testing.T) {
	h, hub := testHandler()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 100 {
			hub.Publish(activity.Demo(time.Now()))
		}
	}()
	for range 100 {
		w := request(h, "GET", "http://localhost:8310/api/snapshot", "localhost:8310", "")
		var s activity.Snapshot
		if json.Unmarshal(w.Body.Bytes(), &s) != nil {
			t.Fatal("torn snapshot")
		}
	}
	<-done
}
func TestSSEMatchesGETExactly(t *testing.T) {
	ts, _ := startHTTP(t)
	req, _ := http.NewRequest("GET", ts.URL+"/api/snapshot", nil)
	req.Host = "localhost:8310"
	response, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(response.Body)
	_ = response.Body.Close()
	stream := connect(t, ts, "")
	defer stream.Body.Close()
	_, frame := readFrame(t, bufio.NewReader(stream.Body))
	if frame != string(data) {
		t.Fatal("HTTP and SSE projections differ")
	}
}

type deadlineRecorder struct {
	*httptest.ResponseRecorder
	deadlines []time.Time
}

func (w *deadlineRecorder) SetWriteDeadline(deadline time.Time) error {
	w.deadlines = append(w.deadlines, deadline)
	return nil
}
func (w *deadlineRecorder) FlushError() error { w.Flush(); return nil }

func TestSSEWriteDeadlineDoesNotExpireQuietConnection(t *testing.T) {
	h, hub := testHandler()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r := httptest.NewRequest("GET", "http://localhost:8310/api/events", nil).WithContext(ctx)
	w := &deadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
	h.ServeHTTP(w, r)
	if len(w.deadlines) != 4 {
		t.Fatal("expected bounded write and reset for retry and initial snapshot", len(w.deadlines))
	}
	for i, deadline := range w.deadlines {
		if deadline.IsZero() != (i%2 == 1) {
			t.Fatal("quiet SSE retained an expiring write deadline")
		}
	}
	waitClients(t, hub, 0)
}

func TestUsageCachedGETPreservesHostOriginAndMethodGuards(t *testing.T) {
	hosts, origins := LocalAuthorities("8310", nil)
	calls := 0
	cached := []byte(`{"version":1,"mode":"live","status":"loading","generatedAt":null,"timezone":"UTC","coverageComplete":false,"coverageNote":"Observed only","pricingScope":"Bedrock estimates","undatedEvents":0,"diagnostics":[],"windows":null,"daily":[]}`)
	h := Handler(NewHub(activity.Empty(time.Now())), Config{Hosts: hosts, Origins: origins, UsageSnapshot: func() []byte { calls++; return cached }})
	for _, tc := range []struct {
		method, host, origin string
		status               int
	}{{"GET", "localhost:8310", "http://localhost:8311", 200}, {"GET", "evil.test:8310", "", 403}, {"GET", "localhost:8310", "http://evil.test", 403}, {"POST", "localhost:8310", "", 405}, {"PUT", "localhost:8310", "", 405}, {"PATCH", "localhost:8310", "", 405}, {"DELETE", "localhost:8310", "", 405}, {"OPTIONS", "localhost:8310", "", 405}, {"HEAD", "localhost:8310", "", 405}} {
		w := request(h, tc.method, "http://localhost:8310/api/usage", tc.host, tc.origin)
		if w.Code != tc.status || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Fatal(tc, w.Code, w.Header())
		}
		if tc.status == 200 && w.Body.String() != string(cached) {
			t.Fatal("GET did not return projected cache unchanged")
		}
	}
	if calls != 1 {
		t.Fatal("guard rejection reached usage cache", calls)
	}
	h, _ = testHandler()
	w := request(h, "GET", "http://localhost:8310/api/usage", "localhost:8310", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"disabled"`) || !strings.Contains(w.Body.String(), `"windows":null`) {
		t.Fatal("missing explicit disabled usage fallback", w.Body.String())
	}
}

func TestProcessRouteIsGuardedAndGETOnly(t *testing.T) {
	hosts, origins := LocalAuthorities("8310", nil)
	calls := 0
	body := []byte(`{"version":"process-v1","pid":1}`)
	h := Handler(NewHub(activity.Empty(time.Now())), Config{Hosts: hosts, Origins: origins, ProcessSnapshot: func() []byte { calls++; return body }})
	for _, tc := range []struct {
		method, host, origin string
		status               int
	}{{"GET", "localhost:8310", "http://localhost:8311", 200}, {"GET", "evil.test:8310", "", 403}, {"GET", "localhost:8310", "http://evil.test", 403}, {"POST", "localhost:8310", "", 405}, {"DELETE", "localhost:8310", "", 405}} {
		w := request(h, tc.method, "http://localhost:8310/api/process", tc.host, tc.origin)
		if w.Code != tc.status || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Fatal(tc, w.Code, w.Header())
		}
		if tc.status == 200 && (w.Body.String() != string(body) || w.Header().Get("Content-Type") != "application/json") {
			t.Fatal("process snapshot not returned unchanged", w.Body.String())
		}
	}
	if calls != 1 {
		t.Fatal("guard rejection reached process snapshot", calls)
	}
	h, _ = testHandler()
	w := request(h, "GET", "http://localhost:8310/api/process", "localhost:8310", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"disabled"`) {
		t.Fatal("missing disabled fallback", w.Body.String())
	}
}
