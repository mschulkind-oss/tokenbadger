package web

import (
	"io/fs"
	"testing"
)

func TestAssetsExcludeBuildPlaceholder(t *testing.T) {
	assets := Assets()
	for _, name := range []string{"dist.placeholder", "../dist.placeholder"} {
		if data, err := fs.ReadFile(assets, name); err == nil {
			t.Fatalf("build placeholder exposed at %s: %s", name, data)
		}
	}
	// Both an unbuilt checkout and a built SPA are legitimate; the HTTP handler
	// supplies the explicit development fallback when index.html is absent.
	if data, err := fs.ReadFile(assets, "index.html"); err == nil && len(data) == 0 {
		t.Fatal("empty embedded frontend")
	}
}
