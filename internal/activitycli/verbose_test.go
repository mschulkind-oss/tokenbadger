package activitycli

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	config "github.com/mschulkind-oss/tokenbadger/internal/discovery"
)

func TestParseOptionsVerboseFlag(t *testing.T) {
	o, err := parseOptions([]string{"--verbose"}, io.Discard)
	if err != nil {
		t.Fatalf("parseOptions(--verbose): %v", err)
	}
	if !o.verbose {
		t.Fatalf("expected verbose=true")
	}
}

func TestProfileVerboseConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "profile.json")
	if err := os.WriteFile(path, []byte(`{"version":1,"verbose":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := config.Load(path)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	if !p.Verbose {
		t.Fatalf("expected Profile.Verbose=true")
	}
}

func TestVerboseHTTPMiddlewareLogsAPIAndErrorsAndPreservesFlusher(t *testing.T) {
	var lines []string
	logf := func(format string, args ...any) {
		lines = append(lines, fmt.Sprintf(format, args...))
	}
	var flusherOK bool
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, flusherOK = w.(http.Flusher)
		switch r.URL.Path {
		case "/api/status":
			w.WriteHeader(http.StatusOK)
		case "/assets/app.js":
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	h := verboseHTTPMiddleware(inner, logf)

	for _, path := range []string{"/api/status", "/assets/app.js", "/missing"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	}
	if !flusherOK {
		t.Fatalf("expected wrapped ResponseWriter to implement http.Flusher")
	}
	if len(lines) != 2 {
		t.Fatalf("expected 2 logged lines (API + 404), got %d: %v", len(lines), lines)
	}
	if !strings.Contains(lines[0], "GET /api/status status=200") {
		t.Fatalf("unexpected first log line: %s", lines[0])
	}
	if !strings.Contains(lines[1], "GET /missing status=404") {
		t.Fatalf("unexpected second log line: %s", lines[1])
	}
}
