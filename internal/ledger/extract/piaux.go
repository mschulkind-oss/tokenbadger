package extract

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
)

const (
	recapSettled  = "settled"
	providerSep   = "/"
	autoModeTag   = ":automode:"
	recapTag      = ":recap:"
	workControlID = ":wc:"
)

// providerUnnamed stands for a recorded provider that is not a valid identifier; it is still not Bedrock.
const providerUnnamed = "?"

var providerID = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// piProvider reads a provider pi recorded: bedrock when it is Amazon Bedrock, else other is its lowercase
// identifier (providerUnnamed when it is not one). Both are zero when none is recorded, so recorded reports
// whether the caller may fall back to the model id.
func piProvider(p string) (bedrock bool, other string, recorded bool) {
	if p = strings.TrimSpace(p); p == "" {
		return false, "", false
	}
	if strings.EqualFold(p, providerBdrk) {
		return true, "", true
	}
	if strings.Contains(strings.ToLower(p), providerBdrkWord) {
		// A Bedrock endpoint under another provider name (a custom provider): not proof of the
		// standard route, and not another provider either. Treated as no provider recorded.
		return false, "", false
	}
	if id := strings.ToLower(p); providerID.MatchString(id) {
		return false, id, true
	}
	return false, providerUnnamed, true
}

// piProviderOrProfile is piProvider, falling back to the model id's Bedrock profile shape when no provider is recorded.
func piProviderOrProfile(p, model string) (bedrock bool, other string) {
	bedrock, other, recorded := piProvider(p)
	if !recorded {
		bedrock = bedrockProfile(model)
	}
	return bedrock, other
}

// bedrockProfile reports a Bedrock inference profile id such as global.openai.gpt-6.1-sol.
func bedrockProfile(model string) bool {
	for _, p := range []string{"global.", "us.", "eu.", "apac.", "jp.", "au."} {
		if rest, ok := strings.CutPrefix(model, p); ok && strings.Contains(rest, ".") {
			return true
		}
	}
	return false
}

func intKey(p *int64) string {
	if p == nil {
		return "-"
	}
	return strconv.FormatInt(*p, 10)
}

// PiAutoModeLine extracts one auto mode log line: message records carry the classifier's usage
// without a row id, so the id is a hash of the record's timestamp, model and token counts.
func PiAutoModeLine(ctx event.FileContext, line []byte) event.Line {
	var row struct {
		Type      string `json:"type"`
		Timestamp string `json:"timestamp"`
		Message   *struct {
			Role     string   `json:"role"`
			Model    string   `json:"model"`
			Provider string   `json:"provider"`
			Usage    *piUsage `json:"usage"`
		} `json:"message"`
	}
	if !decodeObject(line, &row) {
		return event.Line{Skip: event.SkipMalformed}
	}
	m := row.Message
	if row.Type != piTypeMessage || m == nil || m.Role != piRoleAssistant {
		return event.Line{Skip: event.SkipOther}
	}
	if m.Usage == nil || row.Timestamp == "" || ctx.Session == "" {
		return event.Line{Skip: event.SkipIncomplete}
	}
	u := m.Usage
	h := sha256.Sum256([]byte(strings.Join([]string{row.Timestamp, m.Model, intKey(u.Input), intKey(u.Output),
		intKey(u.CacheRead), intKey(u.CacheWrite)}, "\x00")))
	at, hasTime := parseTime(row.Timestamp)
	bedrock, other := piProviderOrProfile(m.Provider, m.Model)
	return event.Line{Responses: []event.Response{{
		Run:           event.RunKey{Harness: event.Pi, Session: ctx.Session},
		ID:            ctx.Session + autoModeTag + hex.EncodeToString(h[:12]),
		At:            at,
		HasTime:       hasTime,
		Model:         m.Model,
		Bedrock:       bedrock,
		OtherProvider: other,
		Terminal:      true,
		Tokens:        piTokens(u, m.Model),
	}}}
}

// PiRecapLine extracts one recap usage line; settled records carry the recap call's usage.
func PiRecapLine(_ event.FileContext, line []byte) event.Line {
	var row struct {
		Phase     string   `json:"phase"`
		AttemptID string   `json:"attemptId"`
		SessionID string   `json:"sessionId"`
		Timestamp string   `json:"timestamp"`
		Model     string   `json:"model"`
		Provider  string   `json:"provider"`
		Usage     *piUsage `json:"usage"`
	}
	if !decodeObject(line, &row) {
		return event.Line{Skip: event.SkipMalformed}
	}
	if row.Phase != recapSettled {
		return event.Line{Skip: event.SkipOther}
	}
	if row.Usage == nil || row.AttemptID == "" || row.SessionID == "" {
		return event.Line{Skip: event.SkipIncomplete}
	}
	at, hasTime := parseTime(row.Timestamp)
	bedrock, other := piProviderOrProfile(row.Provider, row.Model)
	return event.Line{Responses: []event.Response{{
		Run:           event.RunKey{Harness: event.Pi, Session: row.SessionID},
		ID:            row.SessionID + recapTag + row.AttemptID,
		At:            at,
		HasTime:       hasTime,
		Model:         row.Model,
		Bedrock:       bedrock,
		OtherProvider: other,
		Terminal:      true,
		Tokens:        piTokens(row.Usage, row.Model),
	}}}
}

// PiWorkControlLine extracts one work-control call record; each attempt with usage is one model call.
func PiWorkControlLine(_ event.FileContext, line []byte) event.Line {
	if !bytes.Contains(line, []byte(needleUsage)) {
		return event.Line{Skip: event.SkipOther}
	}
	var row struct {
		SessionID        string `json:"sessionId"`
		Purpose          string `json:"purpose"`
		RequestStartedAt *int64 `json:"requestStartedAt"`
		TS               *int64 `json:"ts"`
		BatchIndex       *int64 `json:"batchIndex"`
		Attempts         []struct {
			Model    string   `json:"model"`
			Provider string   `json:"provider"`
			Usage    *piUsage `json:"usage"`
		} `json:"attempts"`
	}
	if !decodeObject(line, &row) {
		return event.Line{Skip: event.SkipMalformed}
	}
	started := row.RequestStartedAt
	if started == nil {
		started = row.TS
	}
	if row.SessionID == "" || started == nil || len(row.Attempts) == 0 {
		return event.Line{Skip: event.SkipIncomplete}
	}
	at := time.UnixMilli(*started).UTC()
	hasTime := at.Year() >= 1 && at.Year() <= 9999
	if !hasTime {
		at = time.Time{}
	}
	base := row.SessionID + workControlID + Label(row.Purpose) + ":" + intKey(started) + ":" + intKey(row.BatchIndex) + ":"
	var out event.Line
	for i, a := range row.Attempts {
		if a.Usage == nil {
			continue
		}
		model := a.Model
		if p, rest, ok := strings.Cut(model, providerSep); ok && strings.EqualFold(p, a.Provider) {
			model = rest
		}
		bedrock, other, _ := piProvider(a.Provider)
		out.Responses = append(out.Responses, event.Response{
			Run:           event.RunKey{Harness: event.Pi, Session: row.SessionID},
			ID:            base + strconv.Itoa(i),
			At:            at,
			HasTime:       hasTime,
			Model:         model,
			Bedrock:       bedrock,
			OtherProvider: other,
			Terminal:      true,
			Tokens:        piTokens(a.Usage, model),
		})
	}
	if len(out.Responses) == 0 {
		out.Skip = event.SkipIncomplete
	}
	return out
}
