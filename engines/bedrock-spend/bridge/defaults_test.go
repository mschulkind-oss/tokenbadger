package bridge

import (
	"context"
	"path/filepath"
	"testing"
)

func TestReadOnlyDefaults(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "cache.sqlite")
	if _, err := OpenReadOnly(ctx, path); err == nil {
		t.Fatal("missing cache accepted")
	}
	e, err := Open(ctx, path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	state, err := e.Advance(ctx, SourceConfig{}, AdvanceOptions{MaxLines: 1})
	if err != nil {
		t.Fatal(err)
	}
	if !state.Complete {
		t.Fatal(state)
	}
	e.Close()
	ro, err := OpenReadOnly(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	if err := ro.VisitUsage(ctx, UsageQuery{}, func(UsageRow) error { return nil }); err != nil {
		t.Fatal(err)
	}
	state, err = ro.CacheState(ctx)
	if err != nil || !state.Complete {
		t.Fatal(state, err)
	}
	if _, err = ro.Advance(ctx, SourceConfig{}, AdvanceOptions{}); err == nil {
		t.Fatal("readonly advance accepted")
	}
}
