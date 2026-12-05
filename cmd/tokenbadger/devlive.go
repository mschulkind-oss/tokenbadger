package main

// Dev live-reload backend for `just dev` (web dashboard only).
//
// The dev server serves static assets from disk (--static-dir) instead of the
// embedded bundle, and this poller watches that directory for changes. Go
// source changes are handled by the Justfile recipe (rebuild + restart); the
// restarted server's armed reload-on-connect covers the browser refresh for
// that case. Static asset changes need no restart: the poller broadcasts a
// dev_reload message over the existing WebSocket connections and app.js
// performs location.reload().
//
// Stdlib only; same package as websocket.go so DeltaHub internals are
// directly accessible.

import (
	"context"
	"encoding/json"
	"io/fs"
	"path/filepath"
	"time"
)

// devReloadConnectWindow bounds reload-on-connect to freshly booted dev
// servers so long-running servers never bounce freshly loaded pages.
const devReloadConnectWindow = 90 * time.Second

// devStaticPollInterval is the mtime poll cadence over the static dir.
const devStaticPollInterval = 500 * time.Millisecond

// SetDevMode enables dev live-reload behavior on the hub and arms the
// one-shot reload-on-connect. Called once at dev server boot.
func (h *DeltaHub) SetDevMode(enabled bool) {
	h.devMu.Lock()
	defer h.devMu.Unlock()
	h.devMode = enabled
	if enabled {
		h.devBoot = time.Now()
		h.devConnectReloadArmed = true
	} else {
		h.devConnectReloadArmed = false
	}
}

// BroadcastDevReload sends {"type":"dev_reload"} to every connected client
// and disarms the reload-on-connect (the reconnect after this reload must
// not trigger a second one).
func (h *DeltaHub) BroadcastDevReload() {
	h.devMu.Lock()
	if !h.devMode {
		h.devMu.Unlock()
		return
	}
	h.devConnectReloadArmed = false
	h.devMu.Unlock()

	payload, err := json.Marshal(map[string]string{"type": "dev_reload"})
	if err != nil {
		return
	}
	h.clientsMu.RLock()
	clients := make([]*wsClient, 0, len(h.clients))
	for c := range h.clients {
		clients = append(clients, c)
	}
	h.clientsMu.RUnlock()
	for _, c := range clients {
		c.enqueue(payload, false)
	}
}

// maybeSendConnectReload sends a one-shot dev_reload to a newly connected
// client when the dev server booted within devReloadConnectWindow. The armed
// flag is consumed on first use so the post-reload reconnect (still inside
// the window) stays stable instead of looping.
func (h *DeltaHub) maybeSendConnectReload(c *wsClient) {
	h.devMu.Lock()
	if !h.devMode || !h.devConnectReloadArmed {
		h.devMu.Unlock()
		return
	}
	if time.Since(h.devBoot) > devReloadConnectWindow {
		h.devConnectReloadArmed = false
		h.devMu.Unlock()
		return
	}
	h.devConnectReloadArmed = false
	h.devMu.Unlock()

	h.sendTo(c, RollupDeltaMessage{Type: "dev_reload"}, false)
}

// startDevLivePoller watches dir for mtime/size changes every 500ms and
// calls hub.BroadcastDevReload() on the first observed delta. The initial
// scan establishes the baseline silently. Stops when ctx is done.
func startDevLivePoller(ctx context.Context, hub *DeltaHub, dir string) {
	if hub == nil || dir == "" {
		return
	}
	snapshot := func() map[string]int64 {
		state := make(map[string]int64)
		_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			if info, err := d.Info(); err == nil {
				state[path] = info.ModTime().UnixNano() ^ info.Size()
			}
			return nil
		})
		return state
	}
	prev := snapshot()
	ticker := time.NewTicker(devStaticPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			cur := snapshot()
			changed := len(cur) != len(prev)
			if !changed {
				for path, sig := range cur {
					if prev[path] != sig {
						changed = true
						break
					}
				}
			}
			prev = cur
			if changed {
				hub.BroadcastDevReload()
			}
		}
	}
}
