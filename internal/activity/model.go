// Package activity defines the projected, privacy-bounded activity-v1 contract.
package activity

import "time"

const Version = 1
const MaxFileBytes = 1 << 20
const MaxItems = 500

type Producer struct {
	ID        string `json:"id"`
	Harness   string `json:"harness"`
	SessionID string `json:"sessionId"`
	Workspace string `json:"workspace"`
	Name      string `json:"name"`
}

type Capabilities struct {
	Children  string `json:"children"`
	Tasks     string `json:"tasks"`
	Attention string `json:"attention"`
	Heartbeat bool   `json:"heartbeat"`
}

type Item struct {
	ID        string     `json:"id"`
	ParentID  *string    `json:"parentId"`
	Kind      string     `json:"kind"`
	Name      string     `json:"name"`
	State     string     `json:"state"`
	Attention string     `json:"attention"`
	Model     string     `json:"model,omitempty"`
	Tool      string     `json:"tool,omitempty"`
	StartedAt *time.Time `json:"startedAt,omitempty"`
	UpdatedAt time.Time  `json:"updatedAt"`
	EndedAt   *time.Time `json:"endedAt,omitempty"`
}

type Publication struct {
	Version      int          `json:"version"`
	Producer     Producer     `json:"producer"`
	ObservedAt   time.Time    `json:"observedAt"`
	Sequence     uint64       `json:"sequence"`
	Capabilities Capabilities `json:"capabilities"`
	Items        []Item       `json:"items"`
	Omitted      int          `json:"omitted"`
}

type Source struct {
	ID           string       `json:"id"`
	Harness      string       `json:"harness"`
	SessionID    string       `json:"sessionId"`
	ObservedAt   time.Time    `json:"observedAt"`
	Sequence     uint64       `json:"sequence"`
	Freshness    string       `json:"freshness"`
	Capabilities Capabilities `json:"capabilities"`
	Items        []Item       `json:"items"`
	Omitted      int          `json:"omitted"`
}

type Workspace struct {
	ID      string   `json:"id"`
	Path    string   `json:"path"`
	Name    string   `json:"name"`
	Sources []Source `json:"sources"`
}

type Diagnostic struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Source  string `json:"source,omitempty"`
}

type Snapshot struct {
	Version     int          `json:"version"`
	GeneratedAt time.Time    `json:"generatedAt"`
	Mode        string       `json:"mode"`
	Workspaces  []Workspace  `json:"workspaces"`
	Diagnostics []Diagnostic `json:"diagnostics"`
}

func Empty(now time.Time) Snapshot {
	return Snapshot{Version: Version, GeneratedAt: now.UTC(), Mode: "live", Workspaces: []Workspace{}, Diagnostics: []Diagnostic{}}
}

func Project(p Publication, now time.Time, staleAfter, terminalRetention time.Duration) Source {
	freshness := "fresh"
	if now.Sub(p.ObservedAt) > staleAfter {
		freshness = "stale"
	}
	if p.ObservedAt.After(now.Add(5 * time.Second)) {
		freshness = "unavailable"
	}
	// Keep ancestors of visible work: a completed or idle parent never hides a running child.
	keep := make(map[string]bool, len(p.Items))
	parents := make(map[string]*string, len(p.Items))
	for _, item := range p.Items {
		parents[item.ID] = item.ParentID
		end := item.UpdatedAt
		if item.EndedAt != nil {
			end = *item.EndedAt
		}
		if item.State != "completed" && item.State != "failed" || now.Sub(end) <= terminalRetention {
			keep[item.ID] = true
		}
	}
	for id := range keep {
		for parent := parents[id]; parent != nil && !keep[*parent]; parent = parents[*parent] {
			keep[*parent] = true
		}
	}
	items := make([]Item, 0, len(p.Items))
	for _, item := range p.Items {
		if keep[item.ID] {
			items = append(items, item)
		}
	}
	return Source{ID: p.Producer.ID, Harness: p.Producer.Harness, SessionID: p.Producer.SessionID, ObservedAt: p.ObservedAt, Sequence: p.Sequence, Freshness: freshness, Capabilities: p.Capabilities, Items: items, Omitted: p.Omitted}
}
