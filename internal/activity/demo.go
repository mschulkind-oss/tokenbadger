package activity

import "time"

// Demo is fabricated in memory and never merges observations from disk.
func Demo(now time.Time) Snapshot {
	s := Empty(now)
	s.Mode = "demo"
	parent := func(id string) *string { return &id }
	item := func(id, kind, name, state, attention string, p *string) Item {
		return Item{ID: id, ParentID: p, Kind: kind, Name: name, State: state, Attention: attention, Model: "Synthetic model", UpdatedAt: now.UTC()}
	}
	items := []Item{
		item("main", "session", "Synthetic main session", "idle", "none", nil),
		item("workflow", "workflow", "Synthetic dashboard build", "running", "none", parent("main")),
		item("backend", "agent", "Synthetic backend writer", "running", "none", parent("workflow")),
		item("frontend", "agent", "Synthetic interface writer", "paused", "supervisor", parent("workflow")),
		item("review", "task", "Synthetic visual review", "queued", "user", parent("frontend")),
		item("tests", "task", "Synthetic offline tests", "completed", "none", parent("backend")),
		item("failure", "task", "Synthetic failed check", "failed", "error", parent("backend")),
	}
	items[2].Tool = "Synthetic test tool"
	capabilities := Capabilities{Children: "partial", Tasks: "partial", Attention: "partial", Heartbeat: true}
	s.Workspaces = []Workspace{{ID: "synthetic-workspace", Path: "/synthetic/demo", Name: "Synthetic demonstration", Sources: []Source{
		{ID: "synthetic-pi", Harness: "pi", SessionID: "synthetic-session", ObservedAt: now.UTC(), Sequence: 1, Freshness: "fresh", Capabilities: capabilities, Items: items, Omitted: 2},
		{ID: "synthetic-claude", Harness: "claude", SessionID: "synthetic-stale-session", ObservedAt: now.Add(-time.Minute).UTC(), Sequence: 1, Freshness: "stale", Capabilities: Capabilities{Children: "unsupported", Tasks: "unsupported", Attention: "partial", Heartbeat: false}, Items: []Item{item("main", "session", "Synthetic stale session (not completed)", "running", "unknown", nil)}},
		{ID: "synthetic-unavailable", Harness: "other", SessionID: "synthetic-unavailable-session", ObservedAt: now.Add(-2 * time.Minute).UTC(), Sequence: 1, Freshness: "unavailable", Capabilities: Capabilities{Children: "unsupported", Tasks: "unsupported", Attention: "unsupported", Heartbeat: false}, Items: []Item{item("main", "session", "Synthetic unavailable observation", "unknown", "unknown", nil)}},
	}}}
	s.Diagnostics = []Diagnostic{{Code: "demo-synthetic", Message: "All observations are synthetic; no source roots are read."}, {Code: "source-unavailable", Message: "Synthetic unavailable-source example.", Source: "synthetic-unavailable"}}
	return s
}
