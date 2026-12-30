package spend

import (
	"math/big"
	"sort"
	"time"
)

func parseEffectiveInstant(s string, endOfDay bool) (time.Time, bool) {
	if s == "" {
		return time.Time{}, false
	}
	if len(s) == 10 {
		t, err := parseTime(s + "T00:00:00Z")
		if err != nil {
			return time.Time{}, false
		}
		if endOfDay {
			t = t.Add(24*time.Hour - time.Nanosecond)
		}
		return t.UTC(), true
	}
	t, err := parseTime(s)
	if err != nil {
		return time.Time{}, false
	}
	return t.UTC(), true
}

func PriceEvent(e Event, c Catalog, q ReportQuery) Price {
	working := e
	associated := e.BillingMetadata != nil
	if associated && e.BillingMetadata.Enriched {
		working.Provider = e.BillingMetadata.Provider
	}
	notes, reasons := []string{}, []string{}
	dims := func(k string) *string {
		switch k {
		case "agent":
			return ptr(working.Agent)
		case "project":
			return working.Project
		case "model":
			return working.Model
		case "provider":
			return working.Provider
		case "route":
			return working.Route
		case "tier":
			return working.Tier
		}
		return nil
	}
	for _, a := range q.Assumptions {
		match := true
		for k, v := range a.Match {
			if str(dims(k)) != v {
				match = false
			}
		}
		if !match {
			continue
		}
		start, _ := boundary(a.From)
		end, _ := boundary(a.Before)
		when := str(working.Timestamp)
		if (start != "" || end != "") && when == "" {
			continue
		}
		if start != "" && when < start || end != "" && when >= end {
			continue
		}
		ks := []string{}
		for k := range a.Values {
			ks = append(ks, k)
		}
		sort.Strings(ks)
		for _, k := range ks {
			v := a.Values[k]
			if str(dims(k)) != "" {
				continue
			}
			switch k {
			case "provider":
				if associated {
					continue
				}
				working.Provider = ptr(v)
			case "model":
				working.Model = ptr(v)
			case "route":
				working.Route = ptr(v)
			case "tier":
				working.Tier = ptr(v)
			default:
				continue
			}
			notes = append(notes, "user-assumption:"+k)
		}
	}
	p := Price{BillingMetadata: e.BillingMetadata, Status: "unpriced", KnownCostUSD: "0", Reasons: reasons, Notes: notes, CatalogRevision: c.Revision, Mode: q.Mode, Currency: "USD", ListEstimate: true}
	provider := str(working.Provider)
	if associated {
		guards := append([]string{}, e.BillingMetadata.Reasons...)
		if provider == "" {
			guards = append(guards, "provider-unknown")
		}
		_, observed := modelRoute(str(working.Model), c)
		if str(working.Route) != "" && observed != "" && str(working.Route) != observed {
			guards = append(guards, "route-evidence-conflict")
		}
		for _, w := range working.Warnings {
			if w == "snapshot-usage-conflict" || w == "snapshot-metadata-conflict" {
				guards = append(guards, "usage-snapshot-conflict")
			}
		}
		if len(guards) > 0 {
			// Billing identity/evidence guards precede exclusion. Usage validation
			// does not: confirmed non-Bedrock counters never enter AWS accounting.
			t, validation := normalize(working.RawUsage, working.Schema)
			p.Tokens = &t
			n, err := tokenSum(t)
			if err != nil {
				guards = append(guards, "token-count-out-of-range")
			}
			for _, v := range validation {
				if v != "missing-token-count" && v != "cache-write-split-invalid" {
					guards = append(guards, v)
				}
			}
			var audit *BillingMetadata
			for _, guard := range guards {
				if guard == "route-evidence-conflict" || guard == "usage-snapshot-conflict" {
					if audit == nil {
						copied := *e.BillingMetadata
						copied.Status = "conflict"
						copied.Enriched = false
						copied.Provider = nil
						copied.ProviderEvidence = "unknown"
						copied.Reasons = append([]string{}, copied.Reasons...)
						audit = &copied
					}
					audit.Reasons = unique(append(audit.Reasons, guard))
					p.BillingMetadata = audit
				}
			}
			p.Reasons = unique(guards)
			p.UnpricedTokens = n
			return p
		}
	}

	if provider != "" && provider != "amazon-bedrock" && provider != "bedrock" {
		p.Status = "excluded"
		p.Reasons = []string{"non-bedrock-provider"}
		return p
	}
	if provider == "" {
		reasons = append(reasons, "provider-unknown")
	}
	t, validation := normalize(working.RawUsage, working.Schema)
	p.Tokens = &t
	reasons = append(reasons, validation...)
	n, countErr := tokenSum(t)
	if countErr != nil {
		reasons = append(reasons, "token-count-out-of-range")
	}
	if !associated && n == 0 && len(validation) == 0 && countErr == nil {
		p.Status = "zero-usage"
		p.CostUSD = ptr("0")
		p.Reasons = reasons
		return p
	}
	model, observed := modelRoute(str(working.Model), c)
	route := str(working.Route)
	if route == "" {
		route = observed
	}
	tier := str(working.TierResolved)
	if tier == "" {
		tier = str(working.Tier)
	}
	if tier == "" {
		tier = str(working.TierRequested)
	}
	candidates := []Rate{}
	tiers := map[string]bool{}
	for _, r := range c.Entries {
		if r.Model == model {
			candidates = append(candidates, r)
			tiers[r.Tier] = true
		}
	}
	if len(candidates) == 0 {
		reasons = append(reasons, "model-price-unknown")
	}
	if route == "" {
		reasons = append(reasons, "route-unknown")
	}
	if str(working.Route) != "" && observed != "" && observed != str(working.Route) {
		reasons = append(reasons, "route-evidence-conflict")
	}
	if tier == "" {
		if !associated && len(tiers) == 1 && tiers["standard"] {
			tier = "standard"
			notes = append(notes, "tier-inferred-standard-only")
		} else {
			reasons = append(reasons, "tier-unknown")
		}
	}
	re, te := "unknown", "inferred-or-unknown"
	if str(working.Route) != "" {
		re = "recorded"
	} else if observed != "" {
		re = "model-prefix"
	}
	if str(working.TierResolved) != "" {
		te = "resolved"
	} else if str(working.Tier) != "" || str(working.TierRequested) != "" {
		te = "recorded"
	}
	if associated {
		for _, note := range notes {
			if note == "user-assumption:route" {
				re = "user-assumption"
			}
			if note == "user-assumption:tier" {
				te = "user-assumption"
			}
		}
	}
	p.Selection = map[string]any{"model": model, "route": ptr(route), "tier": ptr(tier), "provider": working.Provider, "route_evidence": re, "tier_evidence": te}
	matches := []Rate{}
	for _, r := range candidates {
		if r.Route == route && r.Tier == tier {
			matches = append(matches, r)
		}
	}
	if model != "" && route != "" && tier != "" && len(matches) == 0 {
		reasons = append(reasons, "route-tier-price-unsupported")
	}
	when := str(working.Timestamp)
	if when == "" {
		reasons = append(reasons, "timestamp-unknown")
	}
	var selectionAt time.Time
	var hasSelectionAt bool
	if q.Mode == "as_of_current_rates" {
		selectionAt, hasSelectionAt = parseEffectiveInstant(c.CheckedOn, true)
	} else if when != "" {
		selectionAt, hasSelectionAt = parseEffectiveInstant(when, false)
	}
	effective := []Rate{}
	for _, r := range matches {
		if !hasSelectionAt {
			continue
		}
		if r.EffectiveFrom != nil {
			from, ok := parseEffectiveInstant(*r.EffectiveFrom, false)
			if !ok || selectionAt.Before(from) {
				continue
			}
		}
		if r.EffectiveBefore != nil {
			before, ok := parseEffectiveInstant(*r.EffectiveBefore, false)
			if !ok || !selectionAt.Before(before) {
				continue
			}
		}
		effective = append(effective, r)
	}
	var rate *Rate
	if len(effective) != 1 {
		if len(effective) == 0 {
			reasons = append(reasons, "effective-rate-unknown")
		} else {
			reasons = append(reasons, "effective-rate-ambiguous")
		}
	} else {
		rate = &effective[0]
		if rate.EffectiveFrom == nil {
			if q.Mode == "historical" {
				reasons = append(reasons, "historical-rate-start-unverified")
			} else if q.Mode == "best_available" {
				notes = append(notes, "effective-start-unverified-list-estimate")
			}
		}
		if rate.TimePrecision == "date_only_timezone_unverified" {
			notes = append(notes, "sonnet-cutover-UTC-date-assumption")
		}
		if rate.Confidence == "medium" {
			notes = append(notes, "rate-confidence-medium")
		}
		if rate.RouteConfidence == "medium" {
			notes = append(notes, "route-rate-confidence-medium")
		}
		if rate.LongConfidence == "medium" {
			notes = append(notes, "no-Claude-long-premium-found-medium-confidence")
		}
		p.RateID = ptr(rate.RateID)
		p.RateSource = ptr(rate.SourceURL)
	}
	if q.Mode == "as_of_current_rates" {
		notes = append(notes, "not-historical-spend-current-rate-reprice")
	}
	for _, w := range working.Warnings {
		if w == "snapshot-usage-conflict" || w == "snapshot-metadata-conflict" {
			reasons = append(reasons, "usage-snapshot-conflict")
		}
	}
	fatal := false
	for _, r := range reasons {
		if r != "missing-token-count" && r != "cache-write-split-invalid" {
			fatal = true
		}
	}
	cost := new(big.Rat)
	if rate != nil && !fatal {
		long := false
		band := true
		if rate.LongThreshold != nil {
			if t.ContextInput == nil {
				reasons = append(reasons, "context-band-unknown")
				band = false
			} else {
				long = *t.ContextInput > *rate.LongThreshold
			}
		}
		if band {
			component := func(n *int64, key, price string) {
				if n == nil {
					return
				}
				v := new(big.Rat).Mul(new(big.Rat).SetInt64(*n), mustDecimal(price))
				if long {
					if mult, ok := rate.LongMultipliers[key]; ok {
						v.Mul(v, mustDecimal(mult))
					}
				}
				v.Quo(v, new(big.Rat).SetInt64(c.PerTokens))
				cost.Add(cost, v)
			}
			component(t.Input, "input", rate.Input)
			component(t.Output, "output", rate.Output)
			component(t.CacheRead, "cache_read", rate.CacheRead)
			splitBad := false
			for _, r := range reasons {
				if r == "cache-write-split-invalid" {
					splitBad = true
				}
			}
			if !splitBad {
				keys := []string{}
				for ttl := range t.Writes {
					keys = append(keys, ttl)
				}
				sort.Strings(keys)
				for _, key := range keys {
					ttl := key
					n := t.Writes[key]
					if val(n) == 0 {
						continue
					}
					if ttl == "non_1h" {
						others := []string{}
						for k := range rate.CacheWrite {
							if k != "1h" {
								others = append(others, k)
							}
						}
						if len(others) == 1 {
							ttl = others[0]
							notes = append(notes, "cache-ttl-inferred-non-1h-supported-duration")
						} else {
							ttl = "unknown"
						}
					}
					if ttl == "unknown" && len(rate.CacheWrite) == 1 {
						for k := range rate.CacheWrite {
							ttl = k
						}
						notes = append(notes, "cache-ttl-inferred-single-supported-duration")
					}
					price, ok := rate.CacheWrite[ttl]
					if !ok {
						if ttl == "unknown" {
							reasons = append(reasons, "cache-ttl-unknown")
						} else {
							reasons = append(reasons, "cache-ttl-unsupported")
						}
					} else {
						component(n, "cache_write", price)
					}
				}
			}
			if long {
				notes = append(notes, "long-context-entire-request")
			} else {
				notes = append(notes, "standard-context-band")
			}
		}
	}
	p.KnownCostUSD = moneyString(cost)
	p.Reasons = unique(reasons)
	p.Notes = unique(notes)
	if len(p.Reasons) == 0 {
		p.Status = "priced"
		if associated && n == 0 {
			p.Status = "zero-usage"
		}
		p.CostUSD = ptr(p.KnownCostUSD)
	} else {
		p.UnpricedTokens = n
	}
	return p
}
