// Package ledgertest generates synthetic, content-free history files for ledger tests.
package ledgertest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/price"
)

const placeholder = "placeholder"

// Resp describes one response; Blocks lines are written, output growing to Output on the last.
type Resp struct {
	ID, Model, Wire, Tier         string
	At                            time.Time
	NoTime                        bool
	Blocks                        int
	Input, Output, CacheRead      int64
	CW5m, CW1h                    *int64 // nil omits the key
	Unsplit                       *int64 // written only when CW5m and CW1h are both nil
	Terminal, Synthetic, APIError bool
	RequestID                     string // "" omits the key
}

type cacheSplit struct {
	M5 *int64 `json:"ephemeral_5m_input_tokens,omitempty"`
	H1 *int64 `json:"ephemeral_1h_input_tokens,omitempty"`
}

type claudeUsage struct {
	Input     int64       `json:"input_tokens"`
	Output    int64       `json:"output_tokens"`
	CacheRead int64       `json:"cache_read_input_tokens"`
	CacheMake *int64      `json:"cache_creation_input_tokens,omitempty"`
	Split     *cacheSplit `json:"cache_creation,omitempty"`
	Tier      string      `json:"service_tier,omitempty"`
}

type claudeMsg struct {
	ID         string        `json:"id"`
	Model      string        `json:"model"`
	StopReason *string       `json:"stop_reason"`
	Content    []interface{} `json:"content"`
	Usage      claudeUsage   `json:"usage"`
}

type claudeLine struct {
	Type      string    `json:"type"`
	Session   string    `json:"sessionId"`
	Agent     string    `json:"agentId,omitempty"`
	Cwd       string    `json:"cwd,omitempty"`
	Timestamp string    `json:"timestamp,omitempty"`
	Wire      string    `json:"requestedModel,omitempty"`
	RequestID string    `json:"requestId,omitempty"`
	APIError  bool      `json:"isApiErrorMessage,omitempty"`
	Message   claudeMsg `json:"message"`
}

func stamp(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

func ptr(v int64) *int64 { return &v }

// ClaudeLines renders one response's assistant lines for a run.
func ClaudeLines(session, agent, cwd string, r Resp) [][]byte {
	blocks := r.Blocks
	if blocks < 1 {
		blocks = 1
	}
	u := claudeUsage{Input: r.Input, CacheRead: r.CacheRead, Tier: r.Tier}
	switch {
	case r.CW5m != nil || r.CW1h != nil:
		u.Split = &cacheSplit{M5: r.CW5m, H1: r.CW1h}
		var sum int64
		if r.CW5m != nil {
			sum += *r.CW5m
		}
		if r.CW1h != nil {
			sum += *r.CW1h
		}
		u.CacheMake = ptr(sum)
	case r.Unsplit != nil:
		u.CacheMake = ptr(*r.Unsplit)
	}
	model := r.Model
	if r.Synthetic {
		model = "<synthetic>"
	}
	out := make([][]byte, 0, blocks)
	for i := 1; i <= blocks; i++ {
		last := i == blocks
		u.Output = r.Output
		if !last {
			u.Output = min(int64(i), r.Output)
		}
		var stop *string
		if last && r.Terminal {
			s := "end_turn"
			stop = &s
		}
		l := claudeLine{
			Type: "assistant", Session: session, Agent: agent, Cwd: cwd,
			Wire: r.Wire, APIError: r.APIError, RequestID: r.RequestID,
			Message: claudeMsg{
				ID: r.ID, Model: model, StopReason: stop, Usage: u,
				Content: []interface{}{map[string]string{"type": "text", "text": placeholder}},
			},
		}
		if !r.NoTime {
			l.Timestamp = stamp(r.At.Add(time.Duration(i-1) * time.Millisecond))
		}
		out = append(out, mustJSON(l))
	}
	return out
}

// ClaudeLaunch renders an Agent tool call carrying promptBytes of placeholder prompt.
func ClaudeLaunch(session, agent string, at time.Time, toolUseID, alias, agentType, effort string, promptBytes int) []byte {
	stop := "tool_use"
	l := claudeLine{
		Type: "assistant", Session: session, Agent: agent, Cwd: "/placeholder/project",
		Timestamp: stamp(at),
		Message: claudeMsg{
			ID: "msg_launch_" + toolUseID, Model: "claude-fable-5-2", StopReason: &stop,
			Usage: claudeUsage{Input: 1, Output: 1, Tier: "standard"},
			Content: []interface{}{map[string]any{
				"type": "tool_use", "id": toolUseID, "name": "Agent",
				"input": map[string]string{
					"description":   placeholder,
					"prompt":        strings.Repeat("x", max(promptBytes, 0)),
					"subagent_type": agentType,
					"model":         alias,
					"effort":        effort,
				},
			}},
		},
	}
	return mustJSON(l)
}

// ClaudeLaunchResult renders the tool result line for a launch.
func ClaudeLaunchResult(session string, at time.Time, toolUseID, childAgent, resolved string) []byte {
	return mustJSON(map[string]any{
		"type": "user", "sessionId": session, "timestamp": stamp(at),
		"message": map[string]any{"role": "user", "content": []any{
			map[string]string{"type": "tool_result", "tool_use_id": toolUseID},
		}},
		"toolUseResult": map[string]string{
			"agentId": childAgent, "resolvedModel": resolved, "status": "completed",
			"prompt": placeholder, "description": placeholder,
		},
	})
}

// ClaudeSidecar renders agent-<id>.meta.json.
func ClaudeSidecar(alias, agentType, effort, toolUseID string, depth int) []byte {
	return mustJSON(map[string]any{
		"agentType": agentType, "description": placeholder, "effort": effort,
		"model": alias, "toolUseId": toolUseID, "spawnDepth": depth,
	})
}

// Noise renders a non-usage line of about size bytes.
func Noise(session string, size int) []byte {
	base := mustJSON(map[string]string{"type": "system", "sessionId": session, "content": ""})
	return mustJSON(map[string]string{
		"type": "system", "sessionId": session,
		"content": strings.Repeat("x", max(size-len(base), 0)),
	})
}

// PiHeader renders a pi session's first line.
func PiHeader(id, cwd, parent string, at time.Time) []byte {
	return mustJSON(struct {
		Type    string `json:"type"`
		ID      string `json:"id"`
		Cwd     string `json:"cwd"`
		Version int    `json:"version"`
		Time    string `json:"timestamp"`
		Parent  string `json:"parentSession,omitempty"`
	}{"session", id, cwd, 3, stamp(at), parent})
}

type piUsage struct {
	Input      int64 `json:"input"`
	Output     int64 `json:"output"`
	CacheRead  int64 `json:"cacheRead"`
	CacheWrite int64 `json:"cacheWrite"`
}

// PiResponse renders a pi assistant message row; kind is message, usage, compaction or branch_summary.
func PiResponse(kind, rowID string, at time.Time, model, provider string, in, out, cr, cw int64, stop string) []byte {
	u := piUsage{in, out, cr, cw}
	if kind == "message" {
		return mustJSON(map[string]any{
			"type": "message", "id": rowID, "parentId": nil, "timestamp": stamp(at),
			"message": map[string]any{
				"role": "assistant", "model": model, "provider": provider,
				"stopReason": stop, "timestamp": at.UnixMilli(), "usage": u,
				"content": []any{map[string]string{"type": "text", "text": placeholder}},
			},
		})
	}
	return mustJSON(map[string]any{
		"type": kind, "id": rowID, "timestamp": stamp(at),
		"model": model, "provider": provider, "usage": u,
	})
}

// Tree is a coordinator session with workers written to disk.
type Tree struct {
	Root, Project, Session string
	Main                   string
	Agents                 map[string]string
}

const (
	treeSession = "00000000-0000-4000-8000-000000000001"
	treeCwd     = "/placeholder/project"
)

type worker struct{ id, model, alias, toolUse string }

var workers = []worker{
	{"a0000000000000001", "claude-sonnet-5-5", "sonnet", "toolu_placeholder_1"},
	{"a0000000000000002", "claude-haiku-5-5", "haiku", "toolu_placeholder_2"},
	{"a0000000000000003", "claude-opus-5-5", "opus", "toolu_placeholder_3"},
}

func writeLines(t testing.TB, path string, lines [][]byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	for _, l := range lines {
		buf.Write(l)
		buf.WriteByte('\n')
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}

// WriteClaudeTree writes a Fable coordinator with Sonnet, Haiku and Opus workers under root.
func WriteClaudeTree(t testing.TB, root string, at time.Time) Tree {
	t.Helper()
	project := filepath.Join(root, "-placeholder-project")
	tree := Tree{
		Root: root, Project: project, Session: treeSession,
		Main:   filepath.Join(project, treeSession+".jsonl"),
		Agents: map[string]string{},
	}
	sec := func(n int) time.Time { return at.Add(time.Duration(n) * time.Second) }
	const wire = "global.anthropic."
	coord := func(id string, n int, blocks int, in, out, cr int64, w5, w1 *int64, term bool) [][]byte {
		return ClaudeLines(treeSession, "", treeCwd, Resp{
			ID: id, Model: "claude-fable-5-2", Wire: wire + "claude-fable-5-2", Tier: "standard",
			At: sec(n), Blocks: blocks, Input: in, Output: out, CacheRead: cr,
			CW5m: w5, CW1h: w1, Terminal: term,
		})
	}
	var main [][]byte
	main = append(main, coord("msg_coord_1", 0, 3, 1000, 500, 2000, ptr(300), ptr(100), true)...)
	for i, w := range workers {
		main = append(main, ClaudeLaunch(treeSession, "", sec(10+i), w.toolUse, w.alias, "general-purpose", "medium", 4096))
		main = append(main, ClaudeLaunchResult(treeSession, sec(20+i), w.toolUse, w.id, w.model))
	}
	main = append(main, Noise(treeSession, 200))
	main = append(main, coord("msg_coord_2", 30, 2, 1500, 700, 4000, ptr(0), ptr(250), true)...)
	shared := Resp{
		ID: "msg_shared_1", Model: "claude-sonnet-5-5", Wire: wire + "claude-sonnet-5-5", Tier: "standard",
		At: sec(40), Blocks: 2, Input: 200, Output: 80, CacheRead: 300, CW5m: ptr(50), CW1h: ptr(0), Terminal: true,
	}
	main = append(main, ClaudeLines(treeSession, "", treeCwd, shared)...)
	writeLines(t, tree.Main, main)

	subDir := filepath.Join(project, treeSession, "subagents")
	for i, w := range workers {
		r := func(id string, n, blocks int, in, out, cr int64, w5, w1 *int64) [][]byte {
			return ClaudeLines(treeSession, w.id, treeCwd, Resp{
				ID: id, Model: w.model, Wire: wire + w.model, Tier: "standard",
				At: sec(50 + 10*i + n), Blocks: blocks, Input: in, Output: out, CacheRead: cr,
				CW5m: w5, CW1h: w1, Terminal: true,
			})
		}
		k := int64(i + 1)
		var lines [][]byte
		if i == 0 {
			sh := shared
			lines = append(lines, ClaudeLines(treeSession, w.id, treeCwd, sh)...)
		}
		lines = append(lines, r("msg_"+w.alias+"_1", 1, 3, 100*k, 40*k, 500*k, ptr(60*k), ptr(0))...)
		lines = append(lines, r("msg_"+w.alias+"_2", 2, 2, 120*k, 60*k, 700*k, ptr(0), ptr(30*k))...)
		path := filepath.Join(subDir, "agent-"+w.id+".jsonl")
		writeLines(t, path, lines)
		tree.Agents[w.id] = path
		meta := ClaudeSidecar(w.alias, "general-purpose", "medium", w.toolUse, 1)
		if err := os.WriteFile(filepath.Join(subDir, "agent-"+w.id+".meta.json"), meta, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return tree
}

// WritePiTree writes a pi parent session and one child session under root.
func WritePiTree(t testing.TB, root string, at time.Time) (parent, child string) {
	t.Helper()
	dir := filepath.Join(root, "--placeholder-project--")
	const (
		parentID = "11111111-1111-4111-8111-111111111111"
		childID  = "22222222-2222-4222-8222-222222222222"
		model    = "claude-sonnet-5-5"
		provider = "amazon-bedrock"
	)
	base := at.UTC().Format("2006-01-02T15-04-05.000Z") + "_" + parentID
	parent = filepath.Join(dir, base+".jsonl")
	child = filepath.Join(dir, base, childID, "run-0", "session.jsonl")
	sec := func(n int) time.Time { return at.Add(time.Duration(n) * time.Second) }

	writeLines(t, parent, [][]byte{
		PiHeader(parentID, treeCwd, "", at),
		PiResponse("message", "p1", sec(1), model, provider, 100, 50, 200, 30, "stop"),
		PiResponse("usage", "p2", sec(2), model, provider, 10, 5, 0, 0, ""),
		PiResponse("compaction", "p3", sec(3), model, provider, 20, 10, 0, 0, ""),
		PiResponse("branch_summary", "p4", sec(4), model, provider, 30, 15, 0, 0, ""),
		Noise(parentID, 120),
	})
	writeLines(t, child, [][]byte{
		PiHeader(childID, treeCwd, parent, sec(5)),
		PiResponse("message", "c1", sec(6), model, provider, 60, 25, 100, 0, "stop"),
		PiResponse("message", "c2", sec(7), model, provider, 70, 35, 150, 20, "toolUse"),
	})

	// Files a collector must skip; they hold usage-looking placeholder rows.
	art := filepath.Join(dir, "subagent-artifacts")
	row := PiResponse("message", "x1", sec(8), model, provider, 999, 999, 999, 999, "stop")
	writeLines(t, filepath.Join(art, childID+"_worker_transcript.jsonl"), [][]byte{row})
	writeLines(t, filepath.Join(art, childID+"_worker_meta.json"), [][]byte{row})
	writeLines(t, parent+".recap-usage.jsonl", [][]byte{row})
	return parent, child
}

// Append appends lines to a file with a trailing newline each.
func Append(t testing.TB, path string, lines ...[]byte) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for _, l := range lines {
		if _, err := f.Write(append(append([]byte{}, l...), '\n')); err != nil {
			t.Fatal(err)
		}
	}
}

const batchSize = 500

// MillionBatches yields n synthetic responses over sessions as ledger-ready event lines.
func MillionBatches(n, sessions, workersPerSession int, start time.Time) func(yield func(event.FileContext, []event.Line) bool) {
	return func(yield func(event.FileContext, []event.Line) bool) {
		if n <= 0 || sessions <= 0 {
			return
		}
		perSession := 1 + max(workersPerSession, 0)
		runs := sessions * perSession
		var seq int
		for ri := 0; ri < runs; ri++ {
			count := n / runs
			if ri < n%runs {
				count++
			}
			si, wi := ri/perSession, ri%perSession
			ctx := event.FileContext{Harness: event.Claude, Session: fmt.Sprintf("s%06d", si), Subagent: wi > 0}
			if wi > 0 {
				ctx.Agent = fmt.Sprintf("w%03d", wi)
			}
			key := event.RunKey{Harness: event.Claude, Session: ctx.Session, Agent: ctx.Agent}
			for done := 0; done < count; {
				m := min(batchSize, count-done)
				lines := make([]event.Line, m)
				for j := range lines {
					in, out := int64(100+seq%50), int64(10+seq%20)
					w5, w1, cr := int64(seq%7), int64(seq%3), int64(1000+seq%100)
					lines[j] = event.Line{Responses: []event.Response{{
						Run: key, ID: fmt.Sprintf("msg_%s_%s_%d", ctx.Session, ctx.Agent, done+j),
						At: start.Add(time.Duration(seq) * time.Second), HasTime: true,
						Model: "claude-sonnet-5-5", Tier: "standard", Terminal: true,
						Tokens: price.Tokens{Input: &in, Output: &out, CacheRead: &cr, CacheWrite5m: &w5, CacheWrite1h: &w1},
					}}}
					seq++
				}
				done += m
				if !yield(ctx, lines) {
					return
				}
			}
		}
	}
}

// CloudRecord describes one cloud-usage collector.api_request record.
type CloudRecord struct {
	RequestID, Session, Model, Configured, QuerySource string
	At                                                 time.Time
	Bedrock                                            bool
	Input, Output, CacheRead, CacheWrite               int64
}

func observed(v any) map[string]any {
	return map[string]any{"state": "observed", "source": placeholder, "value": v}
}

func unavailable() map[string]any {
	return map[string]any{"state": "unavailable", "source": placeholder}
}

// CloudUsageLine renders one cloud-usage record; an empty RequestID is written unavailable.
func CloudUsageLine(r CloudRecord) []byte {
	req := unavailable()
	if r.RequestID != "" {
		req = observed(r.RequestID)
	}
	bedrock := "unset"
	if r.Bedrock {
		bedrock = "on"
	}
	return mustJSON(map[string]any{
		"schema": placeholder, "source": "collector.api_request", "phase": "result", "record_type": "inference_observation",
		"captured_at": stamp(r.At),
		"identity":    map[string]any{"provider_request": req, "session": observed(r.Session), "agent": unavailable()},
		"models": map[string]any{"response": observed(map[string]string{"identifier": r.Model}),
			"configured": observed(map[string]string{"identifier": r.Configured})},
		"configuration": map[string]any{"bedrock": observed(bedrock)},
		"cache":         map[string]any{"write_duration_buckets": unavailable()},
		"telemetry": map[string]any{
			"input_tokens": observed(r.Input), "output_tokens": observed(r.Output),
			"cache_read_tokens": observed(r.CacheRead), "cache_creation_tokens": observed(r.CacheWrite),
			"query_source": observed(r.QuerySource), "logged_at": observed(stamp(r.At)),
		},
	})
}

// CloudUsageOther renders a cloud-usage record of a type the reader ignores.
func CloudUsageOther(source string, at time.Time) []byte {
	return mustJSON(map[string]any{"source": source, "phase": "result", "captured_at": stamp(at),
		"payload": map[string]string{"text": placeholder}})
}
