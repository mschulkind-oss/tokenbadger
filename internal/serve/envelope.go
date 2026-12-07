// Package serve owns the one JSON envelope browsers and agents both read
// (design §6, parent §7.3). It is a serializer: every field is computed by
// the Derive layer and passed in, so a handler cannot invent a number and a
// CLI command and a web route emit the same shape.
package serve

import (
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/derive"
	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/uistate"
)

// Coverage and Warning are the evidence blocks local.Scan already emits;
// aliased rather than re-declared so the envelope cannot drift from them.
type Coverage = local.Coverage
type Warning = local.Warning

// Stale is one source the freshness strip must name (derive.Freshness).
type Stale = derive.Stale

// AgentLink is the server-built CLI/endpoint pair that reproduces a view
// (design §4.4). The strings come from the route registration that produced
// the payload, never from a JS table.
type AgentLink struct {
	CLI      string `json:"cli"`
	Endpoint string `json:"endpoint"`
}

// ScopeView is the wire form of the global scope. It mirrors
// uistate.Scope's grammar: empty lists mean "all", zero times are omitted.
type ScopeView struct {
	Profile   string   `json:"profile,omitempty"`
	Range     string   `json:"range"`
	Since     string   `json:"since,omitempty"`
	AsOf      string   `json:"as_of,omitempty"`
	Projects  []string `json:"project"`
	Models    []string `json:"model"`
	Providers []string `json:"provider"`
	Harnesses []string `json:"harness"`
	Tags      []string `json:"tag"`
}

// View renders a scope for the wire. Nil lists become empty arrays so a
// consumer never has to distinguish null from "all".
func View(s uistate.Scope) ScopeView {
	return ScopeView{
		Profile:   s.Profile,
		Range:     s.Range,
		Since:     formatTime(s.Since),
		AsOf:      formatTime(s.AsOf),
		Projects:  list(s.Projects),
		Models:    list(s.Models),
		Providers: list(s.Providers),
		Harnesses: list(s.Harnesses),
		Tags:      list(s.Tags),
	}
}

func list(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// Envelope is the key list stated once (plan §7.1): data, coverage,
// warnings, matched, limited, sdk_limited, partial, as_of, grain,
// rate_card_version, tag_scope, plus stale, scope, n, n_unit,
// subscription_model_version and agent_link.
type Envelope struct {
	Data                     any        `json:"data"`
	Coverage                 []Coverage `json:"coverage"`
	Warnings                 []Warning  `json:"warnings"`
	Stale                    []Stale    `json:"stale"`
	Matched                  int        `json:"matched"`
	Limited                  bool       `json:"limited"`
	SDKLimited               bool       `json:"sdk_limited"`
	Partial                  bool       `json:"partial"`
	AsOf                     time.Time  `json:"as_of"`
	Profile                  string     `json:"profile"`
	Scope                    ScopeView  `json:"scope"`
	Grain                    string     `json:"grain"`
	N                        int        `json:"n"`
	NUnit                    string     `json:"n_unit"`
	RateCardVersion          string     `json:"rate_card_version"`
	SubscriptionModelVersion string     `json:"subscription_model_version"`
	TagScope                 []string   `json:"tag_scope"`
	AgentLink                *AgentLink `json:"agent_link,omitempty"`
}

// Params are the envelope fields a handler supplies. Anything it leaves
// zero is serialized honestly: empty arrays, false flags, a zero as_of.
type Params struct {
	Coverage                 []Coverage
	Warnings                 []Warning
	Stale                    []Stale
	Matched                  int
	Limited                  bool
	SDKLimited               bool
	Partial                  bool
	AsOf                     time.Time
	Profile                  string
	Scope                    uistate.Scope
	Grain                    string
	N                        int
	NUnit                    string
	RateCardVersion          string
	SubscriptionModelVersion string
	TagScope                 []string
	AgentLink                *AgentLink
}

// Build wraps a payload in the envelope. It never drops a key: a caller
// that has no value passes the zero one, and the JSON still carries it, so
// "absent" is visible rather than implied.
func Build(data any, p Params) Envelope {
	return Envelope{
		Data:                     data,
		Coverage:                 listCoverage(p.Coverage),
		Warnings:                 listWarnings(p.Warnings),
		Stale:                    listStale(p.Stale),
		Matched:                  p.Matched,
		Limited:                  p.Limited,
		SDKLimited:               p.SDKLimited,
		Partial:                  p.Partial,
		AsOf:                     p.AsOf,
		Profile:                  p.Profile,
		Scope:                    View(p.Scope),
		Grain:                    p.Grain,
		N:                        p.N,
		NUnit:                    p.NUnit,
		RateCardVersion:          p.RateCardVersion,
		SubscriptionModelVersion: p.SubscriptionModelVersion,
		TagScope:                 list(p.TagScope),
		AgentLink:                p.AgentLink,
	}
}

func listCoverage(v []Coverage) []Coverage {
	if v == nil {
		return []Coverage{}
	}
	return v
}

func listWarnings(v []Warning) []Warning {
	if v == nil {
		return []Warning{}
	}
	return v
}

func listStale(v []Stale) []Stale {
	if v == nil {
		return []Stale{}
	}
	return v
}
