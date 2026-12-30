package reconcile

import (
	"fmt"
	"math"
	"sort"
	"strings"
)

// ThreeStreamClass classifies the agreement or divergence among Session History
// (`facts`), Host eBPF (`wire_events`), and Provider Billing (`billed`).
type ThreeStreamClass string

const (
	// 3-stream classifications (when billing is present for the bucket):
	ClassAligned           ThreeStreamClass = "aligned"
	ClassEBPFBlindSpot     ThreeStreamClass = "ebpf_blind_spot"
	ClassUnloggedCaller    ThreeStreamClass = "unlogged_caller"
	ClassPricingOrLagDrift ThreeStreamClass = "pricing_or_settlement_drift"
	ClassDivergentAll      ThreeStreamClass = "divergent_all"

	// 2-stream classifications (when billing is absent for the bucket, e.g. Copilot):
	ClassTwoStreamAligned ThreeStreamClass = "two_stream_aligned"
	ClassWireCaptureGap   ThreeStreamClass = "wire_capture_gap"
	ClassUnloggedWireOnly ThreeStreamClass = "unlogged_wire_only"
	ClassTokenOrCostDrift ThreeStreamClass = "token_or_cost_drift"
)

// ThreeStreamBucket reports independent metrics for all three streams on one
// (provider, day, model) bucket. Streams are never pooled.
type ThreeStreamBucket struct {
	Provider       string           `json:"provider"`
	Day            string           `json:"day"`
	Model          string           `json:"model"`
	Class          ThreeStreamClass `json:"class"`
	SessionTokens  *int64           `json:"session_tokens,omitempty"`
	SessionCostUSD *float64         `json:"session_cost_usd,omitempty"`
	WireTokens     *int64           `json:"wire_tokens,omitempty"`
	WireCostUSD    *float64         `json:"wire_cost_usd,omitempty"`
	BilledTokens   *int64           `json:"billed_tokens,omitempty"`
	BilledCostUSD  *float64         `json:"billed_cost_usd,omitempty"`
	Detail         string           `json:"detail,omitempty"`
}

// ThreeStreamSummary counts buckets by classification.
type ThreeStreamSummary struct {
	TotalBuckets int                      `json:"total_buckets"`
	ByClass      map[ThreeStreamClass]int `json:"by_class"`
}

// ThreeStreamResult is the deterministic output of ReconcileThreeStreams.
type ThreeStreamResult struct {
	Threshold float64             `json:"threshold"`
	Summary   ThreeStreamSummary  `json:"summary"`
	Buckets   []ThreeStreamBucket `json:"buckets"`
}

// ReconcileThreeStreams independently compares Session History (`sessions`),
// Host eBPF (`wire`), and Provider Billing (`billed`) without pooling streams.
//
// When a provider's billing buckets are day-level (`model == "*"`), session and
// wire buckets for that (provider, day) are rolled up to day totals so all three
// streams compare on the exact same grain.
func ReconcileThreeStreams(sessions, wire []ObservedBucket, billed []BilledBucket, opts Options) ThreeStreamResult {
	threshold := opts.Threshold
	if threshold <= 0 {
		threshold = DefaultThreshold
	}

	// Detect (provider, day) pairs where billing is day-level ("*") so we align
	// session and wire to the same day-level grain for those pairs.
	dayLevelBilling := make(map[string]bool)
	for _, b := range billed {
		if strings.TrimSpace(b.Model) == "*" {
			dayLevelBilling[canonicalProvider(b.Provider)+"\x00"+normalizeUTCDay(b.Day)] = true
		}
	}

	type bucketKey struct {
		provider string
		day      string
		model    string
	}
	type triple struct {
		sTok, wTok, bTok    int64
		hasSTok, hasWTok    bool
		hasBTok             bool
		sCost, wCost, bCost float64
		hasSCost, hasWCost  bool
		hasBCost            bool
	}

	grid := make(map[bucketKey]*triple)
	get := func(prov, day, model string) *triple {
		p := canonicalProvider(prov)
		d := normalizeUTCDay(day)
		m := canonicalModel(p, model)
		if dayLevelBilling[p+"\x00"+d] {
			m = "*"
		}
		k := bucketKey{provider: p, day: d, model: m}
		t := grid[k]
		if t == nil {
			t = &triple{}
			grid[k] = t
		}
		return t
	}

	for _, s := range sessions {
		t := get(s.Provider, s.Day, s.Model)
		if s.Tokens != nil {
			t.sTok += *s.Tokens
			t.hasSTok = true
		}
		if s.ShadowCostUSD != nil {
			t.sCost += *s.ShadowCostUSD
			t.hasSCost = true
		}
	}
	for _, w := range wire {
		t := get(w.Provider, w.Day, w.Model)
		if w.Tokens != nil {
			t.wTok += *w.Tokens
			t.hasWTok = true
		}
		if w.ShadowCostUSD != nil {
			t.wCost += *w.ShadowCostUSD
			t.hasWCost = true
		}
	}
	for _, b := range billed {
		t := get(b.Provider, b.Day, b.Model)
		if b.Tokens != nil {
			t.bTok += *b.Tokens
			t.hasBTok = true
		}
		if b.CostUSD != nil {
			t.bCost += *b.CostUSD
			t.hasBCost = true
		}
	}

	keys := make([]bucketKey, 0, len(grid))
	for k := range grid {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].provider != keys[j].provider {
			return keys[i].provider < keys[j].provider
		}
		if keys[i].day != keys[j].day {
			return keys[i].day < keys[j].day
		}
		return keys[i].model < keys[j].model
	})

	res := ThreeStreamResult{
		Threshold: threshold,
		Summary: ThreeStreamSummary{
			TotalBuckets: len(keys),
			ByClass:      make(map[ThreeStreamClass]int),
		},
		Buckets: make([]ThreeStreamBucket, 0, len(keys)),
	}

	for _, k := range keys {
		t := grid[k]
		b := ThreeStreamBucket{
			Provider: k.provider,
			Day:      k.day,
			Model:    k.model,
		}
		if t.hasSTok {
			v := t.sTok
			b.SessionTokens = &v
		}
		if t.hasSCost {
			v := roundUSD6(t.sCost)
			b.SessionCostUSD = &v
		}
		if t.hasWTok {
			v := t.wTok
			b.WireTokens = &v
		}
		if t.hasWCost {
			v := roundUSD6(t.wCost)
			b.WireCostUSD = &v
		}
		if t.hasBTok {
			v := t.bTok
			b.BilledTokens = &v
		}
		if t.hasBCost {
			v := roundUSD6(t.bCost)
			b.BilledCostUSD = &v
		}

		b.Class, b.Detail = classifyThreeStream(b, threshold)
		res.Summary.ByClass[b.Class]++
		res.Buckets = append(res.Buckets, b)
	}
	return res
}

func classifyThreeStream(b ThreeStreamBucket, threshold float64) (ThreeStreamClass, string) {
	hasSession := b.SessionTokens != nil || b.SessionCostUSD != nil
	hasWire := b.WireTokens != nil || b.WireCostUSD != nil
	hasBilled := b.BilledTokens != nil || b.BilledCostUSD != nil

	// Compare both USD and tokens when present; fall back to tokens when cost is absent.
	closePair := func(tokA *int64, costA *float64, tokB *int64, costB *float64) bool {
		if costA != nil && costB != nil {
			if !withinThresholdFloat(*costA, *costB, threshold) {
				return false
			}
			if tokA != nil && tokB != nil {
				return withinThresholdFloat(float64(*tokA), float64(*tokB), threshold)
			}
			return true
		}
		if tokA != nil && tokB != nil {
			return withinThresholdFloat(float64(*tokA), float64(*tokB), threshold)
		}
		return false
	}

	if hasBilled {
		sEqB := hasSession && closePair(b.SessionTokens, b.SessionCostUSD, b.BilledTokens, b.BilledCostUSD)
		wEqB := hasWire && closePair(b.WireTokens, b.WireCostUSD, b.BilledTokens, b.BilledCostUSD)
		sEqW := hasSession && hasWire && closePair(b.SessionTokens, b.SessionCostUSD, b.WireTokens, b.WireCostUSD)

		switch {
		case sEqB && wEqB:
			return ClassAligned, "session, wire, and billing agree within threshold"
		case sEqB && !wEqB:
			return ClassEBPFBlindSpot, "session matches billing; host eBPF wire stream is missing or under-captured"
		case wEqB && !sEqB:
			return ClassUnloggedCaller, "host eBPF wire matches billing; session transcripts missed calls (unlogged caller/subagent)"
		case sEqW:
			return ClassPricingOrLagDrift, "session and host eBPF agree, but provider billing differs (pricing, route, or settlement lag)"
		default:
			return ClassDivergentAll, "session, host eBPF, and billing all diverge beyond threshold"
		}
	}

	// 2-stream mode (no provider billing surface available for this bucket):
	switch {
	case hasSession && !hasWire:
		return ClassWireCaptureGap, "present in session history only (not captured by host eBPF)"
	case hasWire && !hasSession:
		return ClassUnloggedWireOnly, "present in host eBPF wire only (unlogged caller or missing transcript)"
	case closePair(b.SessionTokens, b.SessionCostUSD, b.WireTokens, b.WireCostUSD):
		return ClassTwoStreamAligned, "session history and host eBPF agree within threshold (no billing stream)"
	default:
		return ClassTokenOrCostDrift, fmt.Sprintf("session history and host eBPF diverge beyond %.1f%% threshold", threshold*100)
	}
}

func withinThresholdFloat(a, b, threshold float64) bool {
	if a == b {
		return true
	}
	denom := math.Max(math.Abs(a), math.Abs(b))
	if denom == 0 {
		return true
	}
	const floatEpsilon = 1e-12
	return math.Abs(a-b)/denom <= threshold+floatEpsilon
}

func roundUSD6(v float64) float64 {
	return math.Round(v*1e6) / 1e6
}

// canonicalProvider normalizes provider aliases across streams (e.g.,
// openrouter-200k -> openrouter).
func canonicalProvider(prov string) string {
	p := strings.ToLower(strings.TrimSpace(prov))
	if p == "openrouter" || strings.HasPrefix(p, "openrouter-") {
		return "openrouter"
	}
	return p
}

// canonicalModel normalizes OpenRouter routing tags (:floor, :morph-fp8, etc.),
// 8-digit vs 4-digit release date suffixes (-20261214 <-> -1214), and Bedrock
// cross-region/vendor prefixes & hyphen-vs-dot Claude versions so session
// history, wire events, and provider billing align on one bucket key.
func canonicalModel(provider, model string) string {
	m := strings.TrimSpace(model)
	if m == "" || m == "*" {
		return m
	}
	if provider == "openrouter" {
		if idx := strings.IndexByte(m, ':'); idx > 0 {
			m = m[:idx]
		}
		if len(m) > 9 && m[len(m)-9] == '-' && m[len(m)-8] == '2' && m[len(m)-7] == '0' && isAllDigits(m[len(m)-8:]) {
			m = m[:len(m)-8] + m[len(m)-4:]
		}
	}
	if provider == "bedrock" {
		m = canonicalBedrockModel(m)
	}
	return m
}

func canonicalBedrockModel(model string) string {
	m := strings.ToLower(strings.TrimSpace(model))
	for _, p := range []string{"global.", "us.", "eu.", "ap.", "regional."} {
		m = strings.TrimPrefix(m, p)
	}
	for _, p := range []string{"anthropic.", "openai.", "amazon.", "moonshotai.", "zai.", "openai-", "anthropic-", "amazon-"} {
		m = strings.TrimPrefix(m, p)
	}
	// Strip Bedrock inference-profile version suffix like -v1:0.
	if idx := strings.Index(m, ":0"); idx > 0 && idx == len(m)-2 {
		m = m[:idx]
	}
	m = strings.TrimSuffix(m, "-v1")
	// Normalize claude-<family>-<major>-<minor> (e.g. claude-opus-5-5 -> claude-opus-5.5).
	if strings.HasPrefix(m, "claude-") {
		parts := strings.Split(m, "-")
		if len(parts) >= 4 && len(parts[2]) == 1 && len(parts[3]) == 1 &&
			parts[2][0] >= '0' && parts[2][0] <= '9' && parts[3][0] >= '0' && parts[3][0] <= '9' {
			m = parts[0] + "-" + parts[1] + "-" + parts[2] + "." + parts[3]
		}
	}
	return m
}

func isAllDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return len(s) > 0
}
