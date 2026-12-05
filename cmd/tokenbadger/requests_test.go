package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mschulkind-oss/tokenbadger/internal/provider"
)

func TestRequestsCommand(t *testing.T) {
	d := t.TempDir()
	dir := filepath.Join(d, "pi", "agent", "sessions", "work")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	data := `{"type":"session","id":"private-session"}` + "\n" + `{"type":"message","id":"a","timestamp":"2026-10-02T20:00:00Z","message":{"role":"assistant","provider":"deepseek","model":"deepseek-flash","content":"SECRET","usage":{"input":1,"output":3,"cacheRead":2,"cacheWrite":0},"tokRate":{"schema":1,"decodeRate":123}}}` + "\n" + `{"type":"message","id":"b","timestamp":"2026-10-02T21:00:00Z","message":{"role":"assistant","provider":"deepseek","model":"deepseek-flash","usage":{"input":1,"output":5,"cacheRead":2,"cacheWrite":0}}}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "session.jsonl"), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	var out, diag bytes.Buffer
	code := run([]string{"requests", "--home", d, "--limit", "1", "--since", "2026-10-02T19:00:00Z", "--as-of", "2026-10-03T00:00:00Z"}, &out, &diag, provider.Reader{})
	if code != 0 || strings.Contains(out.String(), "SECRET") || strings.Contains(out.String(), "private-session") || !strings.Contains(out.String(), `"matched": 2`) || !strings.Contains(out.String(), `"output"`) || strings.Contains(out.String(), `"decodeRate": 123`) {
		t.Fatalf("code %d output %s diag %s", code, out.String(), diag.String())
	}
	for _, args := range [][]string{{"requests", "--limit", "-1"}, {"requests", "--since", "bad"}, {"requests", "--agent", "invalid"}, {"requests", "--repo", "nonexistent-repo-xyz"}} {
		out.Reset()
		diag.Reset()
		if run(args, &out, &diag, provider.Reader{}) == 0 {
			t.Fatalf("accepted %v", args)
		}
	}
}

func TestSourcesAndStableKeys(t *testing.T) {
	d := t.TempDir()
	var out, diag bytes.Buffer
	if code := run([]string{"sources", "--home", d}, &out, &diag, provider.Reader{}); code != 0 || strings.Contains(out.String(), d) || !strings.Contains(out.String(), "source_key") {
		t.Fatalf("sources %d: %s %s", code, out.String(), diag.String())
	}
	k1, k2 := opaqueKey("home", "session"), opaqueKey("home", "session")
	if k1 != k2 || k1 == opaqueKey("other", "session") || opaqueKey("ab", "c") == opaqueKey("a", "bc") {
		t.Fatal("unstable or unscoped keys")
	}
}
