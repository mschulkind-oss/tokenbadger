package main

// Tags write/read agreement: `tags add` → `tags list --format json` →
// GET /api/v1/tags all carry the same .data.tags, a duplicate live slug
// fails, and a same-slug supersede keeps the slug resolvable.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

type tagsEnvelopeData struct {
	Data struct {
		Tags []struct {
			Slug  string `json:"slug"`
			Label string `json:"label"`
		} `json:"tags"`
	} `json:"data"`
	Warnings []any `json:"warnings"`
	Partial  bool  `json:"partial"`
	N        int   `json:"n"`
}

func runTagsCLI(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, diag strings.Builder
	code := runTags(args, &out, &diag)
	return code, out.String(), diag.String()
}

func TestTagsAddListEndpointAgree(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	path := filepath.Join(t.TempDir(), "tag_annotations.jsonl")
	code, out, diag := runTagsCLI(t, "add", "--path", path,
		"--slug", "streamlake-pinned", "--label", "Pinned to StreamLake",
		"--since", "2026-10-07T18:12:00Z", "--notes", "floor prioritized list; ERA2",
		"--created-by", "owner")
	if code != 0 {
		t.Fatalf("add exit %d: %s", code, diag)
	}
	if !strings.Contains(out, `"slug":"streamlake-pinned"`) {
		t.Fatalf("add printed %q", out)
	}

	code, out, diag = runTagsCLI(t, "list", "--path", path, "--format", "json")
	if code != 0 {
		t.Fatalf("list exit %d: %s", code, diag)
	}
	var cli tagsEnvelopeData
	if err := json.Unmarshal([]byte(out), &cli); err != nil {
		t.Fatalf("list JSON invalid: %v\n%s", err, out)
	}
	if len(cli.Data.Tags) != 1 || cli.Data.Tags[0].Label != "Pinned to StreamLake" {
		t.Fatalf("list tags = %+v", cli.Data.Tags)
	}

	mux := http.NewServeMux()
	registerTagsRoutes(mux, path)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/tags", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/tags status %d: %s", rec.Code, rec.Body.String())
	}
	var httpEnv tagsEnvelopeData
	if err := json.Unmarshal(rec.Body.Bytes(), &httpEnv); err != nil {
		t.Fatalf("endpoint JSON invalid: %v", err)
	}
	if len(httpEnv.Data.Tags) != len(cli.Data.Tags) || httpEnv.Data.Tags[0] != cli.Data.Tags[0] {
		t.Fatalf("CLI and endpoint disagree: %+v vs %+v", cli.Data.Tags, httpEnv.Data.Tags)
	}
}

func TestTagsDuplicateLiveSlugFails(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	path := filepath.Join(t.TempDir(), "tag_annotations.jsonl")
	base := []string{"add", "--path", path, "--slug", "streamlake-pinned", "--since", "2026-10-07T18:12:00Z"}
	if code, _, diag := runTagsCLI(t, append(base, "--label", "first")...); code != 0 {
		t.Fatalf("first add exit %d: %s", code, diag)
	}
	code, _, diag := runTagsCLI(t, append(base, "--label", "second")...)
	if code != 1 || !strings.Contains(diag, "duplicate_slug") {
		t.Fatalf("duplicate add exit %d, diag %q; want 1/duplicate_slug", code, diag)
	}
}

func TestTagsSameSlugSupersedeKeepsOneCurrent(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	path := filepath.Join(t.TempDir(), "tag_annotations.jsonl")
	if code, _, diag := runTagsCLI(t, "add", "--path", path, "--slug", "streamlake-pinned",
		"--label", "Pinned to StreamLake", "--since", "2026-10-07T18:12:00Z"); code != 0 {
		t.Fatalf("first add exit %d: %s", code, diag)
	}
	code, _, diag := runTagsCLI(t, "add", "--path", path, "--slug", "streamlake-pinned",
		"--supersedes", "streamlake-pinned", "--label", "Pinned to StreamLake (corrected)",
		"--since", "2026-10-07T18:12:00Z")
	if code != 0 {
		t.Fatalf("supersede exit %d: %s", code, diag)
	}
	code, out, _ := runTagsCLI(t, "list", "--path", path, "--format", "json")
	if code != 0 {
		t.Fatalf("list exit %d", code)
	}
	var env tagsEnvelopeData
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatal(err)
	}
	if len(env.Data.Tags) != 1 || env.Data.Tags[0].Label != "Pinned to StreamLake (corrected)" {
		t.Fatalf("current state = %+v", env.Data.Tags)
	}
	// The raw log keeps both lines: nothing on disk is rewritten.
	code, out, _ = runTagsCLI(t, "list", "--path", path, "--include-superseded", "--format", "json")
	if code != 0 {
		t.Fatal("raw list failed")
	}
	var raw tagsEnvelopeData
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		t.Fatal(err)
	}
	if len(raw.Data.Tags) != 2 {
		t.Fatalf("raw log = %+v", raw.Data.Tags)
	}
}
