package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// readOneDevMessage pulls a single queued payload from a test client.
func readOneDevMessage(t *testing.T, c *wsClient) map[string]any {
	t.Helper()
	select {
	case payload := <-c.sendCh:
		var m map[string]any
		if err := json.Unmarshal(payload, &m); err != nil {
			t.Fatalf("unmarshal dev message: %v", err)
		}
		return m
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for dev message")
		return nil
	}
}

func TestDevReloadBroadcast(t *testing.T) {
	hub := NewDeltaHub(DeltaHubOptions{})
	hub.SetDevMode(true)
	c := hub.newTestClient()
	hub.clientsMu.Lock()
	hub.clients[c] = struct{}{}
	hub.clientsMu.Unlock()
	defer hub.removeTestClient(c)

	hub.BroadcastDevReload()
	if got := readOneDevMessage(t, c)["type"]; got != "dev_reload" {
		t.Fatalf("broadcast type = %v, want dev_reload", got)
	}
}

func TestDevReloadConnectOneShot(t *testing.T) {
	hub := NewDeltaHub(DeltaHubOptions{})
	hub.SetDevMode(true)
	c := hub.newTestClient()
	defer hub.removeTestClient(c)

	// Fresh boot: first connect gets the reload...
	hub.maybeSendConnectReload(c)
	if got := readOneDevMessage(t, c)["type"]; got != "dev_reload" {
		t.Fatalf("connect reload type = %v, want dev_reload", got)
	}
	// ...but the post-reload reconnect (still inside the window) must not,
	// otherwise the page would loop forever.
	hub.maybeSendConnectReload(c)
	select {
	case payload := <-c.sendCh:
		t.Fatalf("unexpected second connect reload: %s", payload)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestDevReloadDisabledByDefault(t *testing.T) {
	hub := NewDeltaHub(DeltaHubOptions{})
	c := hub.newTestClient()
	defer hub.removeTestClient(c)

	hub.maybeSendConnectReload(c)
	select {
	case payload := <-c.sendCh:
		t.Fatalf("non-dev hub sent connect reload: %s", payload)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestDevLivePollerBroadcastsOnFileChange(t *testing.T) {
	dir := t.TempDir()
	asset := filepath.Join(dir, "app.js")
	if err := os.WriteFile(asset, []byte("v1"), 0o644); err != nil {
		t.Fatalf("write static file: %v", err)
	}

	hub := NewDeltaHub(DeltaHubOptions{})
	hub.SetDevMode(true)
	c := hub.newTestClient()
	hub.clientsMu.Lock()
	hub.clients[c] = struct{}{}
	hub.clientsMu.Unlock()
	defer hub.removeTestClient(c)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go startDevLivePoller(ctx, hub, dir)

	// Quiet window stays under the 500ms poll cadence, so no tick can have
	// fired yet: any message here means the baseline scan broadcast.
	select {
	case payload := <-c.sendCh:
		t.Fatalf("unexpected dev message before change: %s", payload)
	case <-time.After(200 * time.Millisecond):
	}

	f, err := os.OpenFile(asset, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatalf("open static file for append: %v", err)
	}
	if _, err := f.WriteString("// v2\n"); err != nil {
		f.Close()
		t.Fatalf("append static file: %v", err)
	}
	f.Close()

	// Deadline-based wait: the poller ticks every 500ms, so 5s covers the
	// first post-change tick plus scheduling jitter without a fixed sleep.
	deadline := time.After(5 * time.Second)
	for {
		select {
		case payload := <-c.sendCh:
			var m map[string]any
			if err := json.Unmarshal(payload, &m); err != nil {
				t.Fatalf("unmarshal dev_reload: %v", err)
			}
			if m["type"] != "dev_reload" {
				t.Fatalf("poller broadcast type = %v, want dev_reload", m["type"])
			}
			cancel()
			return
		case <-deadline:
			t.Fatal("timed out waiting for dev_reload after file change")
		}
	}
}
