// Architecture and invariants: docs/reference/usage-ledger.md
//
// Package reconcile implements general bucketed provider reconciliation
// comparing locally observed usage against provider billing records.
package reconcile

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// DefaultThreshold is the default unitless ratio tolerance (2%) for both
// token_drift / billed_tokens and cost_drift / billed_cost.
const DefaultThreshold = 0.02

// ReasonClass names why a bucket or provider did not reconcile cleanly.
type ReasonClass string

const (
	ReasonPriceMismatch       ReasonClass = "price_mismatch"
	ReasonMissingEvents       ReasonClass = "missing_events"
	ReasonDoubleCount         ReasonClass = "double_count"
	ReasonBucketMisalignment  ReasonClass = "bucket_misalignment"
	ReasonNoProviderAPI       ReasonClass = "no_provider_api"
	ReasonProviderUnreachable ReasonClass = "provider_unreachable"
)

// ProviderAvailability describes whether a provider's billing surface can be queried.
type ProviderAvailability string

const (
	ProviderAvailable   ProviderAvailability = "available"
	ProviderNoAPI       ProviderAvailability = "no_provider_api"
	ProviderUnreachable ProviderAvailability = "provider_unreachable"
)

// ProviderStatus reports the reachability/capability of a provider billing surface.
type ProviderStatus struct {
	Provider string               `json:"provider"`
	Status   ProviderAvailability `json:"status"`
	Detail   string               `json:"detail,omitempty"`
}

// ObservedBucket is a locally observed usage record for a (provider, UTC day, model).
type ObservedBucket struct {
	Provider      string   `json:"provider"`
	Day           string   `json:"day"`
	Model         string   `json:"model"`
	Tokens        *int64   `json:"tokens,omitempty"`
	ShadowCostUSD *float64 `json:"shadow_cost_usd,omitempty"`
}

// BilledBucket is a provider-reported billing record for a (provider, UTC day, model).
type BilledBucket struct {
	Provider string   `json:"provider"`
	Day      string   `json:"day"`
	Model    string   `json:"model"`
	Tokens   *int64   `json:"tokens,omitempty"`
	CostUSD  *float64 `json:"cost_usd,omitempty"`
}

// Options configures reconciliation behavior.
type Options struct {
	// Threshold is the maximum allowed relative drift for both tokens and cost.
	// Values <= 0 default to DefaultThreshold (0.02).
	Threshold float64
}

// Finding represents a single reconciliation discrepancy or provider-level notice.
type Finding struct {
	Provider          string      `json:"provider"`
	Day               string      `json:"day,omitempty"`
	Model             string      `json:"model,omitempty"`
	ReasonClass       ReasonClass `json:"reason_class"`
	ObservedTokens    *int64      `json:"observed_tokens"`
	BilledTokens      *int64      `json:"billed_tokens"`
	TokenDrift        *int64      `json:"token_drift"`
	ObservedShadowUSD *float64    `json:"observed_shadow_usd"`
	BilledCostUSD     *float64    `json:"billed_cost_usd"`
	CostDriftUSD      *float64    `json:"cost_drift_usd"`
	DriftRatio        *float64    `json:"drift_ratio"`
	Detail            string      `json:"detail,omitempty"`
}

// Result is the deterministic output of a Reconcile run.
type Result struct {
	Threshold      float64   `json:"threshold"`
	BucketsChecked int       `json:"buckets_checked"`
	BucketsMatched int       `json:"buckets_matched"`
	Findings       []Finding `json:"findings"`
}

type bucketKey struct {
	provider string
	day      string
	model    string
}

type windowKey struct {
	provider string
	model    string
}

type bucketTotals struct {
	tokens *int64
	cost   *float64
}

type evaluatedBucket struct {
	key        bucketKey
	obs        bucketTotals
	bill       bucketTotals
	tokenDrift *int64
	costDrift  *float64
	driftRatio *float64
	matched    bool
	reason     ReasonClass
}

// Reconcile buckets observed and billed records by (provider, UTC day, model),
// evaluates token and cost drift against opts.Threshold (default 0.02),
// detects window-level bucket_misalignment, and emits named findings.
func Reconcile(observed []ObservedBucket, billed []BilledBucket, statuses []ProviderStatus, opts Options) Result {
	threshold := opts.Threshold
	if threshold <= 0 {
		threshold = DefaultThreshold
	}

	findings := make([]Finding, 0)
	skipProviders := make(map[string]bool)
	seenStatus := make(map[string]bool)

	for _, st := range statuses {
		prov := canonicalProvider(st.Provider)
		if prov == "" {
			continue
		}
		switch st.Status {
		case ProviderNoAPI:
			skipProviders[prov] = true
			if !seenStatus[prov] {
				seenStatus[prov] = true
				findings = append(findings, Finding{
					Provider:    prov,
					ReasonClass: ReasonNoProviderAPI,
					Detail:      st.Detail,
				})
			}
		case ProviderUnreachable:
			skipProviders[prov] = true
			if !seenStatus[prov] {
				seenStatus[prov] = true
				findings = append(findings, Finding{
					Provider:    prov,
					ReasonClass: ReasonProviderUnreachable,
					Detail:      st.Detail,
				})
			}
		}
	}

	obsMap := make(map[bucketKey]*bucketTotals)
	billMap := make(map[bucketKey]*bucketTotals)
	allKeys := make(map[bucketKey]struct{})

	for _, o := range observed {
		prov := canonicalProvider(o.Provider)
		if skipProviders[prov] {
			continue
		}
		k := bucketKey{
			provider: prov,
			day:      normalizeUTCDay(o.Day),
			model:    canonicalModel(prov, o.Model),
		}
		allKeys[k] = struct{}{}
		bt := obsMap[k]
		if bt == nil {
			bt = &bucketTotals{}
			obsMap[k] = bt
		}
		addInt64(&bt.tokens, o.Tokens)
		addFloat64(&bt.cost, o.ShadowCostUSD)
	}

	for _, b := range billed {
		prov := canonicalProvider(b.Provider)
		if skipProviders[prov] {
			continue
		}
		k := bucketKey{
			provider: prov,
			day:      normalizeUTCDay(b.Day),
			model:    canonicalModel(prov, b.Model),
		}
		allKeys[k] = struct{}{}
		bt := billMap[k]
		if bt == nil {
			bt = &bucketTotals{}
			billMap[k] = bt
		}
		addInt64(&bt.tokens, b.Tokens)
		addFloat64(&bt.cost, b.CostUSD)
	}

	windowObs := make(map[windowKey]*bucketTotals)
	windowBill := make(map[windowKey]*bucketTotals)
	byWindow := make(map[windowKey][]evaluatedBucket)

	for k := range allKeys {
		var obs, bill bucketTotals
		if o := obsMap[k]; o != nil {
			obs = *o
		}
		if b := billMap[k]; b != nil {
			bill = *b
		}

		ev := evaluateBucket(k, obs, bill, threshold)
		wk := windowKey{provider: k.provider, model: k.model}
		byWindow[wk] = append(byWindow[wk], ev)

		wo := windowObs[wk]
		if wo == nil {
			wo = &bucketTotals{}
			windowObs[wk] = wo
		}
		addInt64(&wo.tokens, obs.tokens)
		addFloat64(&wo.cost, obs.cost)

		wb := windowBill[wk]
		if wb == nil {
			wb = &bucketTotals{}
			windowBill[wk] = wb
		}
		addInt64(&wb.tokens, bill.tokens)
		addFloat64(&wb.cost, bill.cost)
	}

	bucketsChecked := len(allKeys)
	bucketsMatched := 0

	for wk, buckets := range byWindow {
		var wo, wb bucketTotals
		if o := windowObs[wk]; o != nil {
			wo = *o
		}
		if b := windowBill[wk]; b != nil {
			wb = *b
		}
		windowEval := evaluateBucket(bucketKey{provider: wk.provider, model: wk.model}, wo, wb, threshold)

		for _, ev := range buckets {
			if ev.matched {
				bucketsMatched++
				continue
			}
			reason := ev.reason
			detail := ""
			if windowEval.matched {
				reason = ReasonBucketMisalignment
				detail = fmt.Sprintf("window totals for (%s, %s) match within %.4g while UTC day %s drifts", wk.provider, wk.model, threshold, ev.key.day)
			}
			findings = append(findings, Finding{
				Provider:          ev.key.provider,
				Day:               ev.key.day,
				Model:             ev.key.model,
				ReasonClass:       reason,
				ObservedTokens:    copyInt64Ptr(ev.obs.tokens),
				BilledTokens:      copyInt64Ptr(ev.bill.tokens),
				TokenDrift:        copyInt64Ptr(ev.tokenDrift),
				ObservedShadowUSD: copyFloat64Ptr(ev.obs.cost),
				BilledCostUSD:     copyFloat64Ptr(ev.bill.cost),
				CostDriftUSD:      copyFloat64Ptr(ev.costDrift),
				DriftRatio:        copyFloat64Ptr(ev.driftRatio),
				Detail:            detail,
			})
		}
	}

	sort.Slice(findings, func(i, j int) bool {
		if findings[i].Provider != findings[j].Provider {
			return findings[i].Provider < findings[j].Provider
		}
		if findings[i].Day != findings[j].Day {
			return findings[i].Day < findings[j].Day
		}
		if findings[i].Model != findings[j].Model {
			return findings[i].Model < findings[j].Model
		}
		return findings[i].ReasonClass < findings[j].ReasonClass
	})

	return Result{
		Threshold:      threshold,
		BucketsChecked: bucketsChecked,
		BucketsMatched: bucketsMatched,
		Findings:       findings,
	}
}

func evaluateBucket(k bucketKey, obs, bill bucketTotals, threshold float64) evaluatedBucket {
	ev := evaluatedBucket{
		key:  k,
		obs:  obs,
		bill: bill,
	}

	if obs.tokens != nil && bill.tokens != nil {
		d := *obs.tokens - *bill.tokens
		ev.tokenDrift = &d
	}
	if obs.cost != nil && bill.cost != nil {
		d := *obs.cost - *bill.cost
		ev.costDrift = &d
		if *bill.cost > 0 {
			r := d / *bill.cost
			ev.driftRatio = &r
		}
	}

	obsMissing := obs.tokens == nil && obs.cost == nil
	billMissing := bill.tokens == nil && bill.cost == nil

	if obsMissing && !billMissing {
		ev.reason = ReasonMissingEvents
		return ev
	}
	if billMissing && !obsMissing {
		ev.reason = ReasonDoubleCount
		return ev
	}

	tokensAbsentBoth := obs.tokens == nil && bill.tokens == nil
	costAbsentBoth := obs.cost == nil && bill.cost == nil

	// Token match check: both sides must be non-null (unless both lack tokens).
	const floatEpsilon = 1e-12
	tokenMatch := false
	if tokensAbsentBoth {
		tokenMatch = true
	} else if ev.tokenDrift != nil {
		if *bill.tokens > 0 {
			tokenRatio := math.Abs(float64(*ev.tokenDrift)) / float64(*bill.tokens)
			tokenMatch = tokenRatio <= threshold+floatEpsilon
		} else if *bill.tokens == 0 {
			tokenMatch = *ev.tokenDrift == 0
		}
	}

	// Cost match check: both sides must be non-null (unless both lack cost); drift_ratio is nil when billed_cost <= 0.
	costMatch := false
	if costAbsentBoth {
		costMatch = true
	} else if ev.driftRatio != nil {
		costMatch = math.Abs(*ev.driftRatio) <= threshold+floatEpsilon
	} else if ev.costDrift != nil && *bill.cost == 0 && *obs.cost == 0 {
		costMatch = true
	}

	if !(tokensAbsentBoth && costAbsentBoth) && tokenMatch && costMatch {
		ev.matched = true
		return ev
	}

	if !tokenMatch {
		if ev.tokenDrift != nil {
			if *ev.tokenDrift < 0 {
				ev.reason = ReasonMissingEvents
			} else {
				ev.reason = ReasonDoubleCount
			}
			return ev
		}
		if obs.tokens == nil && bill.tokens != nil {
			ev.reason = ReasonMissingEvents
			return ev
		}
		if obs.tokens != nil && bill.tokens == nil {
			ev.reason = ReasonDoubleCount
			return ev
		}
	}

	ev.reason = ReasonPriceMismatch
	return ev
}

func normalizeUTCDay(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.UTC().Format("2006-01-02")
	}
	if t, err := time.Parse("2006-01-02", s); err == nil {
		return t.Format("2006-01-02")
	}
	return s
}

func addInt64(dst **int64, src *int64) {
	if src == nil {
		return
	}
	if *dst == nil {
		v := *src
		*dst = &v
		return
	}
	**dst += *src
}

func addFloat64(dst **float64, src *float64) {
	if src == nil {
		return
	}
	if *dst == nil {
		v := *src
		*dst = &v
		return
	}
	**dst += *src
}

func copyInt64Ptr(p *int64) *int64 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func copyFloat64Ptr(p *float64) *float64 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}
