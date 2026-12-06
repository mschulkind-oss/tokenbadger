package extract

import (
	"bytes"
	"regexp"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/price"
)

const (
	needleAPIRequest = `"collector.api_request"`
	cuSourceRequest  = "collector.api_request"
	cuPhaseResult    = "result"
	cuObserved       = "observed"
	cuBedrockOn      = "on"
	labelOther       = "other"
)

var labelRE = regexp.MustCompile(`^[A-Za-z0-9:_.-]{1,64}$`)

type cuString struct {
	State string `json:"state"`
	Value string `json:"value"`
}

func (f *cuString) get() string {
	if f == nil || f.State != cuObserved {
		return ""
	}
	return f.Value
}

type cuInt struct {
	State string `json:"state"`
	Value *int64 `json:"value"`
}

func (f *cuInt) get() *int64 {
	if f == nil || f.State != cuObserved {
		return nil
	}
	return f.Value
}

type cuModel struct {
	State string `json:"state"`
	Value *struct {
		Identifier string `json:"identifier"`
	} `json:"value"`
}

func (f *cuModel) get() string {
	if f == nil || f.State != cuObserved || f.Value == nil {
		return ""
	}
	return f.Value.Identifier
}

type cuRecord struct {
	Source     string `json:"source"`
	Phase      string `json:"phase"`
	CapturedAt string `json:"captured_at"`
	Identity   struct {
		ProviderRequest *cuString `json:"provider_request"`
		Session         *cuString `json:"session"`
	} `json:"identity"`
	Models struct {
		Response   *cuModel `json:"response"`
		Configured *cuModel `json:"configured"`
	} `json:"models"`
	Configuration struct {
		Bedrock *cuString `json:"bedrock"`
	} `json:"configuration"`
	Telemetry struct {
		Input       *cuInt    `json:"input_tokens"`
		Output      *cuInt    `json:"output_tokens"`
		CacheRead   *cuInt    `json:"cache_read_tokens"`
		CacheWrite  *cuInt    `json:"cache_creation_tokens"`
		QuerySource *cuString `json:"query_source"`
		LoggedAt    *cuString `json:"logged_at"`
	} `json:"telemetry"`
}

// Label bounds a free-form label to a short identifier, else "other".
func Label(s string) string {
	if s == "" || labelRE.MatchString(s) {
		return s
	}
	return labelOther
}

// CloudUsageLine extracts one cloud-usage line; only result-phase collector.api_request records count.
func CloudUsageLine(_ event.FileContext, line []byte) event.Line {
	if !bytes.Contains(line, []byte(needleAPIRequest)) {
		return event.Line{Skip: event.SkipOther}
	}
	var r cuRecord
	if !decodeObject(line, &r) {
		return event.Line{Skip: event.SkipMalformed}
	}
	if r.Source != cuSourceRequest || r.Phase != cuPhaseResult {
		return event.Line{Skip: event.SkipOther}
	}
	t := r.Telemetry
	rec := event.Record{
		RequestID:   r.Identity.ProviderRequest.get(),
		Session:     r.Identity.Session.get(),
		Model:       r.Models.Response.get(),
		WireModel:   r.Models.Configured.get(),
		Bedrock:     r.Configuration.Bedrock.get() == cuBedrockOn,
		QuerySource: Label(t.QuerySource.get()),
		Tokens: price.Tokens{Input: t.Input.get(), Output: t.Output.get(), CacheRead: t.CacheRead.get(),
			CacheWriteUnsplit: t.CacheWrite.get()},
	}
	if rec.RequestID == "" || rec.Session == "" || rec.Tokens.Input == nil || rec.Tokens.Output == nil {
		return event.Line{Skip: event.SkipIncomplete}
	}
	rec.At, rec.HasTime = parseTime(t.LoggedAt.get())
	if !rec.HasTime {
		rec.At, rec.HasTime = parseTime(r.CapturedAt)
	}
	return event.Line{Records: []event.Record{rec}}
}
