package main

// One definition of the 8h since-last-seen floor: it lives in
// derive.BriefFloor, and the client mirror in lastseen.js must equal it. A
// second Go name for 8h, or a drifting mirror, fails here (plan B1).

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/derive"
)

func TestBriefFloorSingleDefinition(t *testing.T) {
	// The mirror: lastseen.js's FLOOR_MS is derive.BriefFloor in milliseconds.
	src, err := os.ReadFile("web/static/lastseen.js")
	if err != nil {
		t.Fatalf("lastseen.js: %v", err)
	}
	const marker = "const FLOOR_MS = "
	i := strings.Index(string(src), marker)
	if i < 0 {
		t.Fatalf("lastseen.js has no FLOOR_MS")
	}
	line := string(src)[i+len(marker):]
	line = line[:strings.Index(line, ";")]
	// The mirror is written as a product of integers; evaluate it.
	product := int64(1)
	for _, part := range strings.Split(line, "*") {
		n, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64)
		if err != nil {
			t.Fatalf("FLOOR_MS = %q: %v", line, err)
		}
		product *= n
	}
	if want := int64(derive.BriefFloor / time.Millisecond); product != want {
		t.Fatalf("FLOOR_MS = %d ms, want derive.BriefFloor = %d ms", product, want)
	}

	// One Go definition: no second 8h name in the derive package.
	deriveDir := filepath.Join("..", "..", "internal", "derive")
	entries, err := os.ReadDir(deriveDir)
	if err != nil {
		t.Fatalf("derive dir: %v", err)
	}
	definitions := 0
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		body, err := os.ReadFile(filepath.Join(deriveDir, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		definitions += strings.Count(string(body), "8 * time.Hour")
	}
	if definitions != 1 {
		t.Fatalf("8 * time.Hour appears %d times in internal/derive, want exactly one (BriefFloor)", definitions)
	}
}
