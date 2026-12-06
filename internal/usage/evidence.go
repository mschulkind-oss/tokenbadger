package usage

import (
	"encoding/json"
	"github.com/mschulkind-oss/bedrock-spend/bridge"
	"math/big"
	"regexp"
	"strings"
	"time"
)

var safeCacheCode = regexp.MustCompile(`^[a-z0-9-]{1,96}$`)
var safeDecimal = regexp.MustCompile(`^[0-9]+(?:\.[0-9]+)?$`)

func decimalString(r *big.Rat) string {
	if r.IsInt() {
		return r.Num().String()
	}
	den := new(big.Int).Set(r.Denom())
	counts := [2]int{}
	for i, p := range []int64{2, 5} {
		factor := big.NewInt(p)
		remainder := new(big.Int)
		for {
			remainder.Mod(den, factor)
			if remainder.Sign() != 0 {
				break
			}
			den.Div(den, factor)
			counts[i]++
		}
	}
	if den.Cmp(big.NewInt(1)) != 0 {
		panic("non-terminating accounting decimal invariant")
	}
	return strings.TrimRight(strings.TrimRight(r.FloatString(max(counts[0], counts[1])), "0"), ".")
}

type clientAccumulator struct {
	sum              big.Rat
	records, missing int64
}

func (c *clientAccumulator) add(amount *string) {
	if amount == nil {
		c.missing = min(maxSafeInteger, c.missing+1)
		return
	}
	// Engine exponent expansion is bounded at 4096 fractional places;
	// 8192 characters also accommodate exact sums without float coercion.
	if len(*amount) > 8192 || !safeDecimal.MatchString(*amount) {
		c.missing = min(maxSafeInteger, c.missing+1)
		return
	}
	n, ok := new(big.Rat).SetString(*amount)
	if !ok || n.Sign() < 0 {
		c.missing = min(maxSafeInteger, c.missing+1)
		return
	}
	c.sum.Add(&c.sum, n)
	c.records = min(maxSafeInteger, c.records+1)
}
func (c *clientAccumulator) result() *ClientCost {
	s := decimalString(&c.sum)
	if s == "" {
		s = "0"
	}
	return &ClientCost{KnownUSD: s, Records: c.records, Missing: c.missing, NonAdditive: true}
}
func combinedClient(a, b clientAccumulator) *ClientCost {
	a.sum.Add(&a.sum, &b.sum)
	a.records = min(maxSafeInteger, a.records+b.records)
	a.missing = min(maxSafeInteger, a.missing+b.missing)
	return a.result()
}

type evidenceAccumulator struct {
	readable, summaryReadable          [4]counter
	summaryClient                      clientAccumulator
	operations, summaries, diagnostics int64
	counters                           [4]counter
	summary                            [4]counter
	client                             clientAccumulator
}

func markPartial(w *Window) {
	w.Pricing.Partial = true
	w.Pricing.CostUSD = nil
	for _, groups := range [][]Group{w.ByModel, w.ByAgent, w.ByWorkspace} {
		for i := range groups {
			groups[i].Pricing.Partial = true
			groups[i].Pricing.CostUSD = nil
		}
	}
}

var readableKeys = []string{"input_tokens", "output_tokens", "cache_read_input_tokens", "cache_creation_input_tokens"}

func addReadable(c *[4]counter, evidence map[string]any) {
	m, _ := evidence["readable_counters"].(map[string]any)
	for i, k := range readableKeys {
		field, _ := m[k].(map[string]any)
		var n *int64
		if field["state"] == "observed" {
			switch v := field["value"].(type) {
			case json.Number:
				if value, e := v.Int64(); e == nil && value >= 0 && value <= maxSafeInteger {
					n = &value
				}
			case float64:
				if v >= 0 && v <= float64(maxSafeInteger) && v == float64(int64(v)) {
					value := int64(v)
					n = &value
				}
			case int64:
				if v >= 0 && v <= maxSafeInteger {
					n = &v
				}
			}
		}
		c[i].add(n)
	}
}
func readableResult(c [4]counter) map[string]CounterEvidence {
	out := map[string]CounterEvidence{}
	for i, k := range readableKeys {
		out[k] = CounterEvidence{KnownSum: c[i].value(), Missing: c[i].missing, NonAdditive: true}
	}
	return out
}
func addCounters(c *[4]counter, t bridge.Tokens) {
	for i, n := range []*int64{t.Input, t.Output, t.CacheRead, t.CacheWrite} {
		c[i].add(n)
	}
}
func counterFields(c [4]counter) (Tokens, Missing) {
	return Tokens{c[0].value(), c[1].value(), c[2].value(), c[3].value()}, Missing{c[0].missing, c[1].missing, c[2].missing, c[3].missing}
}
func (e *evidenceAccumulator) result() *IndependentEvidence {
	t, m := counterFields(e.counters)
	st, sm := counterFields(e.summary)
	return &IndependentEvidence{ReadableCounters: readableResult(e.readable), SummaryReadableCounters: readableResult(e.summaryReadable), SummaryClientCost: e.summaryClient.result(), NonAdditive: true, Operations: e.operations, Tokens: t, Missing: m, SummaryRecords: e.summaries, DiagnosticRecords: e.diagnostics, SummaryObserved: &Observed{Events: e.summaries, Tokens: st, Missing: sm, Writes: map[string]int64{}}}
}
func (w *streamingWindow) addEvidence(row bridge.UsageRow, f fact, d diagnosticCounts) error {
	if f.stamp == nil || f.stamp.Before(w.start) || !f.stamp.Before(w.end) {
		return nil
	}
	switch row.EvidenceRole {
	case "independent-operation":
		w.evidence.operations = min(maxSafeInteger, w.evidence.operations+1)
		addCounters(&w.evidence.counters, row.Event.Tokens)
		w.evidence.client.add(row.ClientCostUSD)
		addReadable(&w.evidence.readable, row.Event.AccountingEvidence)
	case "summary":
		w.evidence.summaries = min(maxSafeInteger, w.evidence.summaries+1)
		addCounters(&w.evidence.summary, row.Event.Tokens)
		addReadable(&w.evidence.summaryReadable, row.Event.AccountingEvidence)
		w.evidence.summaryClient.add(row.ClientCostUSD)
	case "diagnostic":
		w.evidence.diagnostics = min(maxSafeInteger, w.evidence.diagnostics+1)
	}
	return nil
}

// CacheProjection only exports bounded code/count diagnostics and ingestion timestamps.
func CacheProjection(s bridge.UpdateState, now time.Time, maxAge time.Duration) *Cache {
	if maxAge <= 0 {
		maxAge = 30 * time.Second
	}
	d := diagnosticCounts{}
	for _, v := range s.Diagnostics {
		code := "history-source-warning"
		if safeCacheCode.MatchString(v.Code) && len(d) < 128 {
			code = v.Code
		}
		d.add(code, max(1, v.Count))
	}
	return &Cache{Phase: s.Phase, Complete: s.Complete, Stale: !s.Complete || s.Phase != "ready" || s.LastSuccessAt == nil || now.Sub(*s.LastSuccessAt) > maxAge, LastSuccessAt: s.LastSuccessAt, UpdatedAt: s.UpdatedAt, FilesCompleted: max(0, min(maxSafeInteger, s.FilesCompleted)), FilesPending: max(0, min(maxSafeInteger, s.FilesPending)), BytesCommitted: max(0, min(maxSafeInteger, s.BytesCommitted)), Diagnostics: d.list()}
}
