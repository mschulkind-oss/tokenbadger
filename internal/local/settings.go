package local

import (
	"encoding/json"
	"strings"
)

// RequestedSettings attests only historical requested levels, not serialized or server-applied options.
type RequestedSettings struct {
	ThinkingLevel    *string `json:"thinking_level"`
	Provenance       string  `json:"provenance"`
	Status           string  `json:"status"`
	Reason           *string `json:"reason"`
	SettingsEntryKey *string `json:"settings_entry_key"`
	Ancestry         string  `json:"ancestry"`
}
type MessageThinking struct {
	Value      *string `json:"value"`
	Provenance string  `json:"provenance"`
}

func thinking(raw json.RawMessage) *string {
	var s string
	if jsonUnmarshal(raw, &s) != nil {
		return nil
	}
	switch s {
	case "off", "minimal", "low", "medium", "high", "xhigh", "max":
		return &s
	}
	return nil
}
func projectedThinking(raw json.RawMessage) json.RawMessage {
	if s := thinking(raw); s != nil {
		b, _ := jsonMarshal(*s)
		return b
	}
	return json.RawMessage(`null`)
}
func unknownThinking(reason, ancestry string) RequestedSettings {
	return RequestedSettings{Provenance: "unknown", Status: "unknown", Reason: &reason, Ancestry: ancestry}
}

type thinkingNode struct {
	signature   string
	parent      string
	parentState string
	change      bool
	level       *string
	conflict    bool
}
type thinkingTree struct {
	nodes       map[string]thinkingNode
	memo        map[string]RequestedSettings
	unsupported bool
	bounded     bool
}

func newThinkingTree(lines []json.RawMessage) *thinkingTree {
	maps := make([]map[string]json.RawMessage, 0, len(lines))
	for _, b := range lines {
		maps = append(maps, obj(b))
	}
	return buildThinkingTree(maps)
}

// buildThinkingTree takes already-projected parsed lines so the Pi two-pass
// consume path unmarshals each line once. A nil entry behaves like an
// unparsable line: it contributes no node, matching newThinkingTree.
func buildThinkingTree(maps []map[string]json.RawMessage) *thinkingTree {
	t := &thinkingTree{nodes: map[string]thinkingNode{}, memo: map[string]RequestedSettings{}}
	for _, m := range maps {
		if str(m, "type") == "session" {
			if _, present := m["version"]; present {
				if v := field(m, "version"); v == nil || (*v != 2 && *v != 3) {
					t.unsupported = true
				}
			}
			continue
		}
		if str(m, "recordType") != "" {
			t.unsupported = true
		}
		id := str(m, "id")
		if id == "" {
			continue
		}
		if len(t.nodes) >= 200000 {
			t.bounded = true
			continue
		}
		canonical, _ := jsonMarshal(m)
		n := thinkingNode{signature: hashKey(string(canonical)), parentState: "missing", change: str(m, "type") == "thinking_level_change", level: thinking(m["thinkingLevel"])}
		if raw, ok := m["parentId"]; ok {
			n.parentState = "invalid"
			if string(raw) == "null" {
				n.parentState = "root"
			} else if p := str(m, "parentId"); p != "" {
				n.parent = p
				n.parentState = "parent"
			}
		}
		if old, ok := t.nodes[id]; ok {
			n.conflict = old.conflict || old.signature != n.signature
		}
		t.nodes[id] = n
	}
	return t
}

// Resolve iteratively and memoize each path; chronology and the selected leaf are irrelevant.
func (t *thinkingTree) resolve(id string) RequestedSettings {
	if t.unsupported {
		return unknownThinking("unsupported_schema", "invalid")
	}
	if t.bounded {
		return unknownThinking("resource_bound", "invalid")
	}
	path := []string{}
	seen := map[string]bool{}
	cur := id
	var result RequestedSettings
	invalid := false
	for {
		if r, ok := t.memo[cur]; ok {
			result = r
			if r.Reason != nil {
				switch *r.Reason {
				case "cycle", "duplicate_entry_id", "resource_bound":
					invalid = true
				}
			}
			break
		}
		if seen[cur] {
			result = unknownThinking("cycle", "invalid")
			invalid = true
			break
		}
		if len(path) >= 10000 {
			result = unknownThinking("resource_bound", "invalid")
			invalid = true
			break
		}
		n, ok := t.nodes[cur]
		if !ok {
			result = unknownThinking("dangling_parent", "gap")
			break
		}
		seen[cur] = true
		path = append(path, cur)
		if n.conflict {
			result = unknownThinking("duplicate_entry_id", "invalid")
			invalid = true
			break
		}
		switch n.parentState {
		case "root":
			result = unknownThinking("no_explicit_setting", "complete")
		case "missing":
			result = unknownThinking("missing_parent_field", "gap")
		case "invalid":
			result = unknownThinking("invalid_parent", "invalid")
		default:
			cur = n.parent
			continue
		}
		break
	}
	for i := len(path) - 1; i >= 0; i-- {
		key := path[i]
		n := t.nodes[key]
		if !invalid && n.change {
			if n.level == nil {
				result = unknownThinking("invalid_nearest_change", result.Ancestry)
			} else {
				result = RequestedSettings{ThinkingLevel: n.level, Provenance: "pi_parent_ancestry", Status: "known", SettingsEntryKey: &key, Ancestry: result.Ancestry}
			}
		}
		t.memo[key] = result
	}
	return result
}
func (t *thinkingTree) settings(m map[string]json.RawMessage) (*RequestedSettings, *MessageThinking) {
	id := str(m, "id")
	r := t.resolve(id)
	a := &MessageThinking{Provenance: "unknown"}
	a.Value = thinking(obj(m["message"])["thinkingLevel"])
	if a.Value != nil {
		a.Provenance = "assistant_message"
	}
	if r.ThinkingLevel != nil && a.Value != nil && *r.ThinkingLevel != *a.Value {
		reason := "message_ancestry_conflict"
		r.Status = "conflict"
		r.Reason = &reason
	}
	return &r, a
}

// CohortKey retains unknown reasons and provenance; equal unknowns do not attest settings parity.
func (r *RequestedSettings) CohortKey() string {
	if r == nil {
		return "unknown"
	}
	level := "unknown"
	if r.ThinkingLevel != nil {
		level = *r.ThinkingLevel
	}
	reason := "none"
	if r.Reason != nil {
		reason = *r.Reason
	}
	return strings.Join([]string{"requested_thinking", level, r.Provenance, r.Status, r.Ancestry, reason}, ":")
}

// A duplicate accounting identity does not authorize choosing incompatible settings.
func reconcileRequestedDuplicates(a, b *Observation) bool {
	level := func(r *RequestedSettings) *string {
		if r == nil {
			return nil
		}
		return r.ThinkingLevel
	}
	assertion := func(r *MessageThinking) *string {
		if r == nil {
			return nil
		}
		return r.Value
	}
	differs := func(a, b *string) bool { return a != nil && b != nil && *a != *b }
	priorConflict := func(r *RequestedSettings) bool { return r != nil && r.Status == "conflict" }
	conflict := differs(level(a.RequestedSettings), level(b.RequestedSettings)) || differs(assertion(a.MessageRequestedThinkingLevel), assertion(b.MessageRequestedThinkingLevel)) || priorConflict(a.RequestedSettings) || priorConflict(b.RequestedSettings)
	if !conflict {
		// Retain accumulated metadata on both candidates before accounting fidelity
		// chooses a winner. An unknown richer snapshot must not erase an earlier
		// known level or assertion needed to detect conflicts in later copies.
		if level(a.RequestedSettings) != nil && level(b.RequestedSettings) == nil {
			b.RequestedSettings = a.RequestedSettings
		} else if level(b.RequestedSettings) != nil && level(a.RequestedSettings) == nil {
			a.RequestedSettings = b.RequestedSettings
		}
		if assertion(a.MessageRequestedThinkingLevel) != nil && assertion(b.MessageRequestedThinkingLevel) == nil {
			b.MessageRequestedThinkingLevel = a.MessageRequestedThinkingLevel
		} else if assertion(b.MessageRequestedThinkingLevel) != nil && assertion(a.MessageRequestedThinkingLevel) == nil {
			a.MessageRequestedThinkingLevel = b.MessageRequestedThinkingLevel
		}
		conflict = differs(level(a.RequestedSettings), assertion(a.MessageRequestedThinkingLevel)) || differs(level(b.RequestedSettings), assertion(b.MessageRequestedThinkingLevel))
		if !conflict {
			return false
		}
	}
	reason := "duplicate_requested_settings_conflict"
	r := RequestedSettings{Status: "conflict", Provenance: "unknown", Reason: &reason, Ancestry: "invalid"}
	a.RequestedSettings = &r
	b.RequestedSettings = &r
	m := MessageThinking{Provenance: "conflict"}
	a.MessageRequestedThinkingLevel = &m
	b.MessageRequestedThinkingLevel = &m
	return true
}
