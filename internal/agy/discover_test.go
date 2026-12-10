package agy

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAGYResolveInputsFilesDirsAndDedupe(t *testing.T) {
	tmp := t.TempDir()
	sink := filepath.Join(tmp, "sink")
	nested := filepath.Join(sink, "sub")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	f1 := filepath.Join(sink, "a.jsonl")
	f2 := filepath.Join(nested, "b.jsonl")
	ignored := filepath.Join(sink, "notes.txt")
	standalone := filepath.Join(tmp, "custom.log")
	for _, p := range []string{f1, f2, ignored, standalone} {
		if err := os.WriteFile(p, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	linkToF1 := filepath.Join(tmp, "alias.jsonl")
	if err := os.Symlink(f1, linkToF1); err != nil {
		t.Fatal(err)
	}

	got, err := ResolveInputs([]string{sink, f1, linkToF1, standalone})
	if err != nil {
		t.Fatalf("ResolveInputs: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("got %d paths %v, want 3 deduplicated paths", len(got), got)
	}
	if got[0] != f1 || got[1] != f2 || got[2] != standalone {
		t.Fatalf("unexpected paths order/content: %v", got)
	}

	if _, err := ResolveInputs([]string{filepath.Join(tmp, "missing.jsonl")}); err == nil {
		t.Fatal("expected error for missing explicit input")
	}
}

func TestAGYDiscoverStatuslineLogsSessionRootsAndJailHomes(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	xdgData := filepath.Join(tmp, "xdg-data")
	extraRoot := filepath.Join(tmp, "extra-root")

	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", xdgData)
	t.Setenv("TOKENBADGER_SESSION_ROOTS", home+string(os.PathListSeparator)+extraRoot+string(os.PathListSeparator)+home)

	wantFiles := []string{
		filepath.Join(xdgData, "tokenbadger", "agy-statusline.jsonl"),
		filepath.Join(home, "agy-capture", "statusline.jsonl"),
		filepath.Join(home, "agy-capture", "jail-shared.jsonl"),
		filepath.Join(home, ".local", "share", "yolo-jail", "home", "agy-capture", "shared.jsonl"),
		filepath.Join(home, ".local", "share", "yolo-jail", "agents", "claude", "home", "jail-1", "agy-capture", "statusline.jsonl"),
		filepath.Join(home, ".local", "share", "yolo-jail", "agents", "pi", "home", "agy-capture", "statusline.jsonl"),
		filepath.Join(extraRoot, ".yolo", "unified-home", "agy-capture", "statusline.jsonl"),
		filepath.Join(extraRoot, "code", "demo", ".yolo", "home", "agy-capture", "statusline.jsonl"),
		filepath.Join(extraRoot, "code", "demo", ".yolo", "setups", "dev", "home", "agy-capture", "statusline.jsonl"),
	}
	for _, p := range wantFiles {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// Symlinked duplicate pointing to ~/agy-capture/statusline.jsonl must be deduplicated.
	dupLink := filepath.Join(extraRoot, ".yolo", "home", "agy-capture", "statusline.jsonl")
	if err := os.MkdirAll(filepath.Dir(dupLink), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(wantFiles[1], dupLink); err != nil {
		t.Fatal(err)
	}

	got := DiscoverStatuslineLogs()
	if len(got) != len(wantFiles) {
		t.Fatalf("discovered %d files %v, want %d %v", len(got), got, len(wantFiles), wantFiles)
	}
	seen := map[string]bool{}
	for _, p := range got {
		seen[p] = true
	}
	for _, want := range wantFiles {
		if !seen[want] {
			t.Fatalf("missing discovered file %q in %v", want, got)
		}
	}
}
