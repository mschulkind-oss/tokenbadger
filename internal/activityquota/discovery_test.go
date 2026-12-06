package activityquota

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestDiscoveryQuotaUsesRefreshedWorkspaceRoots(t *testing.T) {
	home := t.TempDir()
	root := t.TempDir()
	os.Mkdir(filepath.Join(root, ".claude"), 0700)
	os.WriteFile(filepath.Join(root, ".claude", ".credentials.json"), []byte(`{"claudeAiOauth":{"accessToken":"synthetic-token"}}`), 0600)
	var generations atomic.Int32
	var calls atomic.Int32
	s := start(context.Background(), Options{HomeDir: home, StateDir: filepath.Join(t.TempDir(), "quota"), Interval: 10 * time.Millisecond, Inventory: func() []string {
		if generations.Add(1) == 1 {
			return nil
		}
		return []string{root}
	}}, func(context.Context, string, time.Time, time.Duration) (providerResponse, error) {
		calls.Add(1)
		return providerResponse{status: 200, result: providerResult{}}, nil
	}, filepath.Join(t.TempDir(), "lock"), "")
	defer s.Close()
	deadline := time.Now().Add(3 * time.Second)
	for calls.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if calls.Load() == 0 {
		t.Fatal("new shared workspace root was not consumed")
	}
}
