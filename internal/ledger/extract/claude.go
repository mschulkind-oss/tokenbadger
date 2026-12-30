package extract

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/price"
)

type claudeUsage struct {
	Input         *int64 `json:"input_tokens"`
	Output        *int64 `json:"output_tokens"`
	CacheRead     *int64 `json:"cache_read_input_tokens"`
	CacheWrite    *int64 `json:"cache_creation_input_tokens"`
	CacheCreation *struct {
		Ephemeral5m *int64 `json:"ephemeral_5m_input_tokens"`
		Ephemeral1h *int64 `json:"ephemeral_1h_input_tokens"`
	} `json:"cache_creation"`
	ServiceTier string `json:"service_tier"`
}

type claudeItem struct {
	Type      string `json:"type"`
	ID        string `json:"id"`
	Name      string `json:"name"`
	ToolUseID string `json:"tool_use_id"`
	Input     *struct {
		Model        string `json:"model"`
		SubagentType string `json:"subagent_type"`
		Effort       string `json:"effort"`
	} `json:"input"`
}

type claudeRow struct {
	Type           string `json:"type"`
	SessionID      string `json:"sessionId"`
	AgentID        string `json:"agentId"`
	Timestamp      string `json:"timestamp"`
	Cwd            string `json:"cwd"`
	RequestedModel string `json:"requestedModel"`
	Provider       string `json:"provider"`
	RequestID      string `json:"requestId"`
	IsAPIError     bool   `json:"isApiErrorMessage"`
	ToolUseResult  *struct {
		AgentID       string `json:"agentId"`
		ResolvedModel string `json:"resolvedModel"`
	} `json:"toolUseResult"`
	Message *struct {
		ID         string       `json:"id"`
		Model      string       `json:"model"`
		StopReason *string      `json:"stop_reason"`
		Usage      *claudeUsage `json:"usage"`
		Content    []claudeItem `json:"content"`
	} `json:"message"`
}

// decodeObject decodes a JSON object into v. Type mismatches on unread shapes are
// tolerated; only non-objects and syntax errors report false.
func decodeObject(b []byte, v any) bool {
	t := bytes.TrimLeft(b, " \t\r\n")
	if len(t) == 0 || t[0] != '{' {
		return false
	}
	err := json.Unmarshal(b, v)
	var syn *json.SyntaxError
	return !errors.As(err, &syn)
}

// parseTime accepts RFC 3339 forms; a year outside 1 to 9999 counts as absent.
func parseTime(s string) (time.Time, bool) {
	if s == "" {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		t, err = time.Parse("2006-01-02T15:04:05.999999999-0700", s)
		if err != nil {
			return time.Time{}, false
		}
	}
	if y := t.Year(); y < 1 || y > 9999 {
		return time.Time{}, false
	}
	return t, true
}

// ClaudeLine extracts one complete Claude Code transcript line, newline removed.
func ClaudeLine(ctx event.FileContext, line []byte) event.Line {
	if !bytes.Contains(line, []byte(needleUsage)) &&
		!bytes.Contains(line, []byte(needleToolUse)) &&
		!bytes.Contains(line, []byte(needleToolUseResult)) {
		return event.Line{}
	}
	var row claudeRow
	if !decodeObject(line, &row) {
		return event.Line{Skip: event.SkipMalformed}
	}
	out := event.Line{Cwd: row.Cwd}
	run := event.RunKey{Harness: event.Claude, Session: ctx.Session, Agent: ctx.Agent}
	if row.SessionID != "" {
		run.Session = row.SessionID
	}
	if row.AgentID != "" {
		run.Agent = row.AgentID
	}
	at, hasTime := parseTime(row.Timestamp)

	switch row.Type {
	case typeAssistant:
		if row.Message == nil {
			return out
		}
		m := row.Message
		if m.Model == modelSynthetic {
			out.Skip = event.SkipSynthetic
			return out
		}
		if row.IsAPIError {
			out.Skip = event.SkipAPIError
			return out
		}
		if m.Usage != nil && m.ID != "" {
			u := m.Usage
			r := event.Response{
				Run: run, ID: m.ID, RequestID: row.RequestID, At: at, HasTime: hasTime,
				Model: m.Model, WireModel: row.RequestedModel, Tier: u.ServiceTier,
				Bedrock: strings.HasPrefix(m.ID, idPrefixBdrk) ||
					strings.Contains(row.RequestedModel, wireBdrk) ||
					row.Provider == providerBdrk,
				Terminal: m.StopReason != nil && *m.StopReason != "",
				Tokens: price.Tokens{
					Input: u.Input, Output: u.Output, CacheRead: u.CacheRead,
				},
			}
			if u.CacheCreation != nil && (u.CacheCreation.Ephemeral5m != nil || u.CacheCreation.Ephemeral1h != nil) {
				r.Tokens.CacheWrite5m = u.CacheCreation.Ephemeral5m
				r.Tokens.CacheWrite1h = u.CacheCreation.Ephemeral1h
			} else {
				r.Tokens.CacheWriteUnsplit = u.CacheWrite
			}
			out.Responses = append(out.Responses, r)
		}
		for _, it := range m.Content {
			if it.Type != typeToolUse || it.ID == "" || (it.Name != toolAgent && it.Name != toolTask) {
				continue
			}
			l := event.Launch{Parent: run, ToolUseID: it.ID, At: at, HasTime: hasTime}
			if it.Input != nil {
				l.Alias, l.AgentType, l.Effort = it.Input.Model, it.Input.SubagentType, it.Input.Effort
			}
			out.Launches = append(out.Launches, l)
		}
	case typeUser:
		if row.Message == nil || row.ToolUseResult == nil {
			return out
		}
		if row.ToolUseResult.AgentID == "" && row.ToolUseResult.ResolvedModel == "" {
			return out
		}
		for _, it := range row.Message.Content {
			if it.Type != typeToolRes || it.ToolUseID == "" {
				continue
			}
			out.Results = append(out.Results, event.LaunchResult{
				Parent: run, ToolUseID: it.ToolUseID,
				ChildAgent: row.ToolUseResult.AgentID, ResolvedModel: row.ToolUseResult.ResolvedModel,
			})
		}
	}
	return out
}

// ClaudeSidecar decodes one agent-<id>.meta.json body.
func ClaudeSidecar(ctx event.FileContext, body []byte) (event.Sidecar, error) {
	var s struct {
		Model      string `json:"model"`
		AgentType  string `json:"agentType"`
		Effort     string `json:"effort"`
		ToolUseID  string `json:"toolUseId"`
		SpawnDepth *int64 `json:"spawnDepth"`
	}
	if !decodeObject(body, &s) {
		return event.Sidecar{}, ErrSidecar
	}
	return event.Sidecar{
		Harness: event.Claude, Session: ctx.Session, Agent: ctx.Agent,
		ToolUseID: s.ToolUseID, Alias: s.Model, AgentType: s.AgentType,
		Effort: s.Effort, Depth: s.SpawnDepth,
	}, nil
}
