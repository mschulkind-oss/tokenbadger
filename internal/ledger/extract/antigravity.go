package extract

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/price"
)

type antigravityRow struct {
	StepIndex       *int64 `json:"step_index"`
	Type            string `json:"type"`
	CreatedAt       string `json:"created_at"`
	Model           string `json:"model"`
	Content         string `json:"content"`
	InputTokens     *int64 `json:"input_tokens"`
	CacheReadTokens *int64 `json:"cache_read_tokens"`
	OutputTokens    *int64 `json:"output_tokens"`
}

// AntigravityLine extracts one step from an Antigravity brain transcript.jsonl file.
// Only step metadata, model-selection changes on USER_INPUT lines, and numeric token
// counters are inspected; arbitrary prompt/response content is never persisted.
func AntigravityLine(ctx event.FileContext, line []byte) event.Line {
	if len(bytes.TrimSpace(line)) == 0 {
		return event.Line{}
	}
	var row antigravityRow
	if err := json.Unmarshal(line, &row); err != nil {
		return event.Line{Skip: event.SkipMalformed}
	}

	if row.Type == "USER_INPUT" && row.Content != "" {
		if model := antigravityModelSelection(row.Content); model != "" && ctx.Carry != nil {
			*ctx.Carry = event.Carried{
				Model:         model,
				OtherProvider: "antigravity",
			}
		}
	}

	if row.InputTokens == nil && row.CacheReadTokens == nil && row.OutputTokens == nil {
		return event.Line{}
	}

	model := strings.TrimSpace(row.Model)
	inferred := false
	if ctx.Carry != nil {
		if model != "" {
			*ctx.Carry = event.Carried{
				Model:         model,
				OtherProvider: "antigravity",
			}
		} else if ctx.Carry.Model != "" {
			model = ctx.Carry.Model
			inferred = true
		}
	}

	id := ""
	if row.StepIndex != nil {
		id = fmt.Sprintf("%s:step:%d", ctx.Session, *row.StepIndex)
	} else {
		sum := sha256.Sum256(line)
		id = fmt.Sprintf("%s:line:%s", ctx.Session, hex.EncodeToString(sum[:8]))
	}

	at, hasTime := parseTime(row.CreatedAt)
	return event.Line{Responses: []event.Response{{
		Run:           event.RunKey{Harness: event.Antigravity, Session: ctx.Session},
		ID:            id,
		At:            at,
		HasTime:       hasTime,
		Model:         model,
		Bedrock:       false,
		OtherProvider: "antigravity",
		Terminal:      true,
		Tokens: price.Tokens{
			Input:     row.InputTokens,
			Output:    row.OutputTokens,
			CacheRead: row.CacheReadTokens,
		},
		ModelInferred: inferred,
		Kind:          event.ResponseKindAssistant,
	}}}
}

func antigravityModelSelection(content string) string {
	trimmed := strings.TrimLeft(content, " \t")
	const prefix = "Model Selection from "
	if !strings.HasPrefix(trimmed, prefix) {
		return ""
	}
	rest := trimmed[len(prefix):]
	if nl := strings.IndexAny(rest, "\r\n"); nl >= 0 {
		rest = rest[:nl]
	}
	end := strings.Index(rest, ". No need")
	if end < 0 {
		return ""
	}
	rest = rest[:end]
	k := strings.Index(rest, " to ")
	if k <= 0 {
		return ""
	}
	label := strings.TrimSpace(rest[k+len(" to "):])
	label = strings.TrimSuffix(label, ".")
	label = strings.Trim(label, "`\"'")
	for _, suffix := range []string{" (High)", " (Medium)", " (Low)"} {
		if strings.HasSuffix(label, suffix) {
			label = strings.TrimSpace(strings.TrimSuffix(label, suffix))
			break
		}
	}
	if len(label) == 0 || len(label) > 128 {
		return ""
	}
	for i := 0; i < len(label); i++ {
		c := label[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if !isAlphaNum && c != ' ' && c != '-' && c != '_' && c != '.' && c != '/' && c != ':' {
			return ""
		}
	}
	return label
}
