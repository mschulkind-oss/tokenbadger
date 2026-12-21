package extract

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/price"
)

type piUsage struct {
	Input      *int64 `json:"input"`
	Output     *int64 `json:"output"`
	CacheRead  *int64 `json:"cacheRead"`
	CacheWrite *int64 `json:"cacheWrite"`
	// CacheWrite1h is pi's one-hour subset of CacheWrite; pi records it for Anthropic models only.
	CacheWrite1h *int64 `json:"cacheWrite1h"`
}

type piProviderResponse struct {
	Headers map[string]string `json:"headers"`
}

var piRequestIDHeaders = []string{
	"request-id",
	"x-request-id",
	"x-amzn-requestid",
	"x-goog-request-id",
	"x-openrouter-request-id",
}

func piRequestID(pr *piProviderResponse) string {
	if pr == nil || len(pr.Headers) == 0 {
		return ""
	}
	for _, want := range piRequestIDHeaders {
		if v := strings.TrimSpace(pr.Headers[want]); v != "" {
			if len(v) > 128 {
				return v[:128]
			}
			return v
		}
	}
	for _, want := range piRequestIDHeaders {
		for k, v := range pr.Headers {
			if strings.EqualFold(k, want) {
				if trimmed := strings.TrimSpace(v); trimmed != "" {
					if len(trimmed) > 128 {
						return trimmed[:128]
					}
					return trimmed
				}
			}
		}
	}
	return ""
}

var piKindPattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

// OpenRouter returns its generation ID as top-level response body id (current gen- form and documented
// historical gen_<ULID>). Match only that bounded shape; never trim or slice a body ID.
var piOpenRouterGenerationIDPattern = regexp.MustCompile(`^gen[-_][A-Za-z0-9][A-Za-z0-9-]{0,123}$`)

func piOpenRouterGenerationID(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return ""
	}
	var id string
	if err := json.Unmarshal(trimmed, &id); err != nil {
		return ""
	}
	if !piOpenRouterGenerationIDPattern.MatchString(id) {
		return ""
	}
	return id
}

// piResponseRequestID matches the wire tap precedence: for OpenRouter, a valid top-level response-body
// generation ID wins; otherwise fall back to the allowlisted providerResponse request-id headers.
func piResponseRequestID(provider string, responseID json.RawMessage, pr *piProviderResponse) string {
	if _, other, _ := piProvider(provider); other == "openrouter" {
		if id := piOpenRouterGenerationID(responseID); id != "" {
			return id
		}
	}
	return piRequestID(pr)
}

type piRow struct {
	Type              string                `json:"type"`
	ID                string                `json:"id"`
	Kind              string                `json:"kind"` // usage rows: e.g. compaction_failed
	Timestamp         string                `json:"timestamp"`
	Cwd               string                `json:"cwd"`
	ParentSession     string                `json:"parentSession"`
	Provider          string                `json:"provider"`
	Model             string                `json:"model"`
	ModelID           string                `json:"modelId"` // model_change rows
	Usage             *piUsage              `json:"usage"`
	ResponseID        json.RawMessage       `json:"responseId"`
	ResponseIDs       []json.RawMessage     `json:"responseIds"`
	ProviderResponse  *piProviderResponse   `json:"providerResponse"`
	ProviderResponses []*piProviderResponse `json:"providerResponses"`
	RequestIDs        []string              `json:"requestIds"`
	Message           *struct {
		Role             string              `json:"role"`
		Model            string              `json:"model"`
		Provider         string              `json:"provider"`
		StopReason       string              `json:"stopReason"`
		Timestamp        *int64              `json:"timestamp"`
		Usage            *piUsage            `json:"usage"`
		ResponseID       json.RawMessage     `json:"responseId"`
		ProviderResponse *piProviderResponse `json:"providerResponse"`
	} `json:"message"`
}

// piMultiRequestIDs collects all distinct stage request IDs for an aggregated Pi row
// (compaction, branch_summary, usage), returning the primary RequestID and any additional
// distinct ExtraRequestIDs in deterministic order.
func piMultiRequestIDs(provider string, row *piRow) (string, []string) {
	seen := make(map[string]struct{})
	var all []string
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" {
			return
		}
		if _, dup := seen[id]; dup {
			return
		}
		seen[id] = struct{}{}
		all = append(all, id)
	}
	add(piResponseRequestID(provider, row.ResponseID, row.ProviderResponse))
	for _, id := range row.RequestIDs {
		add(id)
	}
	n := len(row.ProviderResponses)
	if len(row.ResponseIDs) > n {
		n = len(row.ResponseIDs)
	}
	for i := 0; i < n; i++ {
		var rid json.RawMessage
		if i < len(row.ResponseIDs) {
			rid = row.ResponseIDs[i]
		}
		var pr *piProviderResponse
		if i < len(row.ProviderResponses) {
			pr = row.ProviderResponses[i]
		}
		add(piResponseRequestID(provider, rid, pr))
	}
	if len(all) == 0 {
		return "", nil
	}
	if len(all) == 1 {
		return all[0], nil
	}
	return all[0], all[1:]
}

// PiLine extracts one complete pi session line, newline removed.
func PiLine(ctx event.FileContext, line []byte) event.Line {
	if !bytes.Contains(line, []byte(needleUsage)) && !bytes.Contains(line, []byte(needlePiSession)) &&
		(ctx.Carry == nil || !bytes.Contains(line, []byte(needlePiModelChange))) {
		return event.Line{}
	}
	var row piRow
	if !decodeObject(line, &row) {
		return event.Line{Skip: event.SkipMalformed}
	}
	if row.Type == piTypeModelChange {
		// The user switched models: later summary rows run on the new model, though no response names it yet.
		if c := ctx.Carry; c != nil && strings.TrimSpace(row.ModelID) != "" {
			bedrock, other, _ := piProvider(row.Provider)
			*c = event.Carried{Model: row.ModelID, Bedrock: bedrock, OtherProvider: other}
		}
		return event.Line{}
	}
	if row.Type == piTypeSession {
		return event.Line{
			Header: &event.Header{Session: row.ID, Cwd: row.Cwd, ParentSession: row.ParentSession},
			Cwd:    row.Cwd,
		}
	}

	var (
		u               *piUsage
		model           string
		provider        = row.Provider
		requestID       string
		extraRequestIDs []string
		terminal        bool
		kind            string
		at              time.Time
		hasTime         bool
	)
	switch row.Type {
	case piTypeMessage:
		m := row.Message
		if m == nil || m.Role != piRoleAssistant || m.Usage == nil {
			return event.Line{}
		}
		u, model, terminal = m.Usage, m.Model, m.StopReason != ""
		kind = event.ResponseKindAssistant
		if strings.TrimSpace(provider) == "" {
			provider = m.Provider
		}
		requestID = piResponseRequestID(provider, m.ResponseID, m.ProviderResponse)
		if m.Timestamp != nil {
			at, hasTime = time.UnixMilli(*m.Timestamp).UTC(), true
			if y := at.Year(); y < 1 || y > 9999 {
				at, hasTime = time.Time{}, false
			}
		} else {
			at, hasTime = parseTime(row.Timestamp)
		}
	case piTypeUsage, piTypeCompaction, piTypeBranchSummary:
		if row.Usage == nil {
			return event.Line{}
		}
		u, model, terminal = row.Usage, row.Model, true
		requestID, extraRequestIDs = piMultiRequestIDs(provider, &row)
		switch row.Type {
		case piTypeCompaction:
			kind = event.ResponseKindCompaction
		case piTypeBranchSummary:
			kind = event.ResponseKindBranchSummary
		default:
			if strings.TrimSpace(row.Kind) == "subagent" {
				// Parent-session subagent usage rows roll up a child subagent run whose
				// own session.jsonl turns are already ingested; skip to avoid double-billing.
				return event.Line{Skip: event.SkipOther}
			}
			kind = event.ResponseKindUsage
			if k := strings.TrimSpace(row.Kind); piKindPattern.MatchString(k) {
				kind = k
			}
		}
		at, hasTime = parseTime(row.Timestamp)
	default:
		return event.Line{}
	}
	if row.ID == "" {
		return event.Line{Skip: event.SkipMalformed}
	}
	key := ctx.Session
	if ctx.IDPrefix != "" {
		key = ctx.IDPrefix
	}
	bedrock, other, _ := piProvider(provider)
	// A Bedrock-named custom provider counts as no provider for the channel, but it is still the row's own.
	recorded := strings.TrimSpace(provider) != ""
	inferred := false
	if c := ctx.Carry; c != nil {
		if strings.TrimSpace(model) != "" {
			*c = event.Carried{Model: model, Bedrock: bedrock, OtherProvider: other}
		} else if c.Model != "" {
			// Pi records no model on compaction, branch-summary and usage rows; the call ran on the session's
			// current model, which is the nearest earlier response's in file order. A provider the row records wins.
			model, inferred = c.Model, true
			if !recorded {
				bedrock, other = c.Bedrock, c.OtherProvider
			}
		}
	}
	return event.Line{Responses: []event.Response{{
		Run:             event.RunKey{Harness: event.Pi, Session: ctx.Session},
		ID:              key + ":" + row.ID,
		At:              at,
		HasTime:         hasTime,
		Model:           model,
		Bedrock:         bedrock,
		OtherProvider:   other,
		Terminal:        terminal,
		Tokens:          piTokens(u, model),
		ModelInferred:   inferred,
		RequestID:       requestID,
		ExtraRequestIDs: extraRequestIDs,
		Kind:            kind,
	}}}
}

// piTokens splits cache writes when pi recorded the one-hour subset of a Claude response;
// Anthropic's only cache durations are five minutes and one hour, so the rest is five-minute.
func piTokens(u *piUsage, model string) price.Tokens {
	t := price.Tokens{Input: u.Input, Output: u.Output, CacheRead: u.CacheRead, CacheWriteUnsplit: u.CacheWrite}
	w, h := u.CacheWrite, u.CacheWrite1h
	if w == nil || h == nil || *h < 0 || *h > *w || !strings.Contains(model, "claude-") {
		return t
	}
	five := *w - *h
	t.CacheWrite5m, t.CacheWrite1h, t.CacheWriteUnsplit = &five, h, nil
	return t
}
