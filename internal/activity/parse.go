package activity

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

var ErrInvalid = errors.New("invalid activity-v1 snapshot")
var safeProducer = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

func SafeProducerID(id string) bool {
	return safeProducer.MatchString(id) && !strings.Contains(id, "..")
}

// Pointer fields distinguish missing/null required values from legitimate zero values.
// Only these named fields are projected; unknown fields never reach the HTTP response.
type publicationInput struct {
	Version  *int `json:"version"`
	Producer *struct {
		ID        *string `json:"id"`
		Harness   *string `json:"harness"`
		SessionID *string `json:"sessionId"`
		Workspace *string `json:"workspace"`
		Name      *string `json:"name"`
	} `json:"producer"`
	ObservedAt   *string `json:"observedAt"`
	Sequence     *uint64 `json:"sequence"`
	Capabilities *struct {
		Children  *string `json:"children"`
		Tasks     *string `json:"tasks"`
		Attention *string `json:"attention"`
		Heartbeat *bool   `json:"heartbeat"`
	} `json:"capabilities"`
	Items   *[]itemInput `json:"items"`
	Omitted *int         `json:"omitted"`
}
type itemInput struct {
	ID        *string         `json:"id"`
	ParentID  json.RawMessage `json:"parentId"`
	Kind      *string         `json:"kind"`
	Name      *string         `json:"name"`
	State     *string         `json:"state"`
	Attention *string         `json:"attention"`
	Model     *string         `json:"model"`
	Tool      *string         `json:"tool"`
	StartedAt *string         `json:"startedAt"`
	UpdatedAt *string         `json:"updatedAt"`
	EndedAt   *string         `json:"endedAt"`
}

func bounded(s *string, max int, empty bool) bool {
	return s != nil && (empty || *s != "") && len(*s) <= max && utf8.ValidString(*s) && !strings.ContainsAny(*s, "\x00\r\n")
}
func member(s *string, values ...string) bool {
	if s == nil {
		return false
	}
	for _, value := range values {
		if *s == value {
			return true
		}
	}
	return false
}
func timestamp(s *string) (time.Time, error) {
	if !bounded(s, 64, false) {
		return time.Time{}, ErrInvalid
	}
	t, err := time.Parse(time.RFC3339Nano, *s)
	if err != nil {
		return time.Time{}, ErrInvalid
	}
	return t.UTC(), nil
}
func optionalTime(s *string) (*time.Time, error) {
	if s == nil {
		return nil, nil
	}
	t, err := timestamp(s)
	return &t, err
}

func Parse(data []byte) (Publication, error) {
	var p Publication
	if len(data) > MaxFileBytes || !utf8.Valid(data) {
		return p, ErrInvalid
	}
	var in publicationInput
	d := json.NewDecoder(bytes.NewReader(data))
	if d.Decode(&in) != nil {
		return p, ErrInvalid
	}
	var extra any
	if d.Decode(&extra) != io.EOF {
		return p, ErrInvalid
	}
	if in.Version == nil || *in.Version != Version || in.Producer == nil || in.Capabilities == nil || in.Sequence == nil || in.Omitted == nil || *in.Omitted < 0 || *in.Omitted > 1_000_000_000 || in.Items == nil || len(*in.Items) > MaxItems {
		return p, ErrInvalid
	}
	pr, c := in.Producer, in.Capabilities
	if !bounded(pr.ID, 128, false) || !SafeProducerID(*pr.ID) || !member(pr.Harness, "pi", "claude", "other") || !bounded(pr.SessionID, 128, false) || !bounded(pr.Workspace, 4096, false) || !bounded(pr.Name, 160, true) || !member(c.Children, "complete", "partial", "unsupported") || !member(c.Tasks, "complete", "partial", "unsupported") || !member(c.Attention, "complete", "partial", "unsupported") || c.Heartbeat == nil {
		return p, ErrInvalid
	}
	observed, err := timestamp(in.ObservedAt)
	if err != nil {
		return p, err
	}
	p = Publication{Version: Version, Producer: Producer{ID: *pr.ID, Harness: *pr.Harness, SessionID: *pr.SessionID, Workspace: *pr.Workspace, Name: *pr.Name}, ObservedAt: observed, Sequence: *in.Sequence, Capabilities: Capabilities{Children: *c.Children, Tasks: *c.Tasks, Attention: *c.Attention, Heartbeat: *c.Heartbeat}, Items: make([]Item, 0, len(*in.Items)), Omitted: *in.Omitted}
	ids := map[string]int{}
	for _, i := range *in.Items {
		if !bounded(i.ID, 128, false) || !bounded(i.Name, 160, true) || !member(i.Kind, "session", "agent", "workflow", "task") || !member(i.State, "idle", "running", "queued", "paused", "completed", "failed", "unknown") || !member(i.Attention, "none", "user", "supervisor", "error", "unknown") || len(i.ParentID) == 0 || i.Model != nil && !bounded(i.Model, 160, true) || i.Tool != nil && !bounded(i.Tool, 80, true) {
			return Publication{}, ErrInvalid
		}
		if _, ok := ids[*i.ID]; ok {
			return Publication{}, ErrInvalid
		}
		var parent *string
		if json.Unmarshal(i.ParentID, &parent) != nil || parent != nil && !bounded(parent, 128, false) {
			return Publication{}, ErrInvalid
		}
		updated, e1 := timestamp(i.UpdatedAt)
		start, e2 := optionalTime(i.StartedAt)
		end, e3 := optionalTime(i.EndedAt)
		if e1 != nil || e2 != nil || e3 != nil {
			return Publication{}, ErrInvalid
		}
		item := Item{ID: *i.ID, ParentID: parent, Kind: *i.Kind, Name: *i.Name, State: *i.State, Attention: *i.Attention, StartedAt: start, UpdatedAt: updated, EndedAt: end}
		if i.Model != nil {
			item.Model = *i.Model
		}
		if i.Tool != nil {
			item.Tool = *i.Tool
		}
		ids[item.ID] = len(p.Items)
		p.Items = append(p.Items, item)
	}
	// Reject cycles, but retain dangling edges: partial capabilities legitimately omit parents.
	visited := make([]uint8, len(p.Items))
	var visit func(int) bool
	visit = func(n int) bool {
		if visited[n] == 1 {
			return false
		}
		if visited[n] == 2 {
			return true
		}
		visited[n] = 1
		if parent := p.Items[n].ParentID; parent != nil {
			if next, ok := ids[*parent]; ok && !visit(next) {
				return false
			}
		}
		visited[n] = 2
		return true
	}
	for i := range p.Items {
		if !visit(i) {
			return Publication{}, ErrInvalid
		}
	}
	return p, nil
}

func HasMissingParent(p Publication) bool {
	ids := map[string]bool{}
	for _, i := range p.Items {
		ids[i.ID] = true
	}
	for _, i := range p.Items {
		if i.ParentID != nil && !ids[*i.ParentID] {
			return true
		}
	}
	return false
}
