package backtest

import (
	"encoding/json"
	"sort"
	"strconv"
	"time"
)

func keyID(k key) string { b, _ := json.Marshal(k); return string(b) }
func newResiduals() residuals {
	return residuals{ByLineType: map[string]map[string]string{}, UnmatchedBilling: []residual{}, UnmatchedEstimate: []estimateCohort{}, AdjustmentRows: map[string]map[string]int64{}, AdjustmentMissing: map[string]int64{}}
}
func emptyChannel(known string, complete *string) amountChannel {
	return amountChannel{EstimateKnown: known, EstimateComplete: complete, BilledKnown: "0"}
}
func resultFromEstimate(e estimateCohort) resultCohort {
	c := resultCohort{Key: e.Key, Meter: map[string]amountChannel{}, Unblended: emptyChannel(e.Pricing.KnownUSD, e.Pricing.CompleteUSD), Public: emptyChannel(e.Pricing.KnownUSD, e.Pricing.CompleteUSD), Net: emptyChannel(e.Pricing.KnownUSD, e.Pricing.CompleteUSD), Flags: []string{}, PricingProvenance: e.Pricing.Provenance}
	for _, m := range meterNames {
		known := "0"
		if e.Tokens[m] != nil {
			known = strconv.FormatInt(*e.Tokens[m], 10)
		}
		var complete *string
		if e.Tokens[m] != nil && e.Missing[m] == 0 {
			complete = text(known)
		}
		c.Meter[m] = emptyChannel(known, complete)
	}
	return c
}
func addChannel(c *amountChannel, v string) error {
	c.Rows++
	if v == "" {
		c.Missing++
		return nil
	}
	s, e := plus(c.BilledKnown, v)
	if e != nil {
		return e
	}
	c.BilledKnown = s
	return nil
}
func finishChannel(c *amountChannel) {
	if c.Rows == 0 {
		return
	}
	c.KnownDelta = difference(c.BilledKnown, c.EstimateKnown)
	if c.Missing == 0 {
		c.BilledComplete = text(c.BilledKnown)
	}
	if c.BilledComplete != nil && c.EstimateComplete != nil {
		c.CompleteDelta = difference(*c.BilledComplete, *c.EstimateComplete)
		c.RelativeDelta = ratio(*c.CompleteDelta, *c.EstimateComplete)
	}
}
func estimateValid(e estimate, s scope, h string) error {
	if e.Version != 1 || e.Kind != "offline-billing-estimate" || e.Interval != s.Interval || e.Cutoff != s.Interval.End || e.Source.ScopeHash != h || !hashPattern.MatchString(e.Source.DatabaseHash) || e.Source.Integrity != "ok" || !e.Source.ClosedAcknowledged || e.CoverageComplete || len(e.Cohorts) > maxKeys {
		return fail("invalid-schema")
	}
	seen := map[string]bool{}
	lo, hi, _ := s.Interval.times()
	for _, c := range e.Cohorts {
		if !validDimensions(c.Key.dimensions) || !label(c.Key.Scope) || c.Key.Currency != "USD" {
			return fail("invalid-schema")
		}
		day, err := time.Parse("2006-01-02", c.Key.Day)
		if err != nil || day.Before(lo) || !day.Before(hi) || seen[keyID(c.Key)] {
			return fail("invalid-schema")
		}
		seen[keyID(c.Key)] = true
		if _, err := decimal(c.Pricing.KnownUSD); err != nil {
			return err
		}
		if c.Pricing.CompleteUSD != nil {
			if _, err := decimal(*c.Pricing.CompleteUSD); err != nil {
				return err
			}
			if c.Pricing.Partial {
				return fail("invalid-schema")
			}
		}
		for _, m := range meterNames {
			v, ok := c.Tokens[m]
			n, nok := c.Missing[m]
			if !ok || !nok || n < 0 || v != nil && *v < 0 {
				return fail("invalid-schema")
			}
		}
		for _, p := range c.Pricing.Provenance {
			if !label(p.CatalogRevision) || !label(p.Mode) || !label(p.RateID) || !label(p.RateSource) {
				return fail("invalid-schema")
			}
		}
	}
	return nil
}
func addResidual(r *inputs, c *comparison, b billingRow, reason string) error {
	for i := range c.Residuals.UnmatchedBilling {
		v := &c.Residuals.UnmatchedBilling[i]
		if v.Reason == reason && v.Currency == b.currency {
			v.Rows++
			if b.unblended == "" {
				v.Missing++
			} else {
				s, e := plus(v.Known, b.unblended)
				if e != nil {
					return e
				}
				v.Known = s
			}
			return nil
		}
	}
	if len(c.Residuals.UnmatchedBilling) >= maxKeys {
		return fail("bound-exceeded")
	}
	if err := r.key(); err != nil {
		return err
	}
	v := residual{Reason: reason, Currency: b.currency, Known: "0", Rows: 1}
	if b.unblended == "" {
		v.Missing = 1
	} else {
		v.Known = b.unblended
	}
	c.Residuals.UnmatchedBilling = append(c.Residuals.UnmatchedBilling, v)
	return nil
}
func mapping(s scope, b billingRow) (*binding, *meterMapping, string) {
	var meter *meterMapping
	for i := range s.Meters {
		m := &s.Meters[i]
		if m.Source == b.source {
			if meter != nil {
				return nil, nil, "ambiguous-mapping"
			}
			meter = m
		}
	}
	if meter == nil || meter.TokenMultiplier == "" || !validDimensions(meter.Dimensions) {
		return nil, nil, "unmatchable-mapping"
	}
	valid := false
	for _, m := range meterNames {
		valid = valid || m == meter.Meter
	}
	if !valid || meter.Meter == "cacheWrite" && (meter.CacheWriteTTL == nil || (*meter.CacheWriteTTL != "5m" && *meter.CacheWriteTTL != "30m" && *meter.CacheWriteTTL != "1h")) {
		return nil, nil, "unmatchable-mapping"
	}
	var binding *binding
	for i := range s.Bindings {
		v := &s.Bindings[i]
		if v.UsageAccount == b.account && v.Dimensions == meter.Dimensions {
			if binding != nil {
				return nil, nil, "ambiguous-mapping"
			}
			binding = v
		}
	}
	if binding == nil {
		return nil, nil, "unmatchable-mapping"
	}
	return binding, meter, ""
}
func compare(r *inputs, s scope, sh string, e estimate, eh string, deliveryName, priorName string) (comparison, error) {
	c := comparison{UnmatchedSelected: e.UnmatchedSelected, document: document{1, "offline-billing-comparison"}, Interval: s.Interval, SourcePrecision: "cur2-declared-double-csv-preserved", CostBasis: "unblended-Usage-lines", EstimateHash: eh, ScopeHash: sh, Provenance: projectProvenance(s.Provenance), MappingProvenance: []provenance{}, BillingState: "pending", Flags: []string{"scope-unverified-assertion"}, Cohorts: []resultCohort{}, Residuals: newResiduals(), Diagnostics: map[string]int64{}, Cache: e.Cache, Nonadditive: e.Nonadditive}
	for _, b := range s.Bindings {
		c.MappingProvenance = append(c.MappingProvenance, projectProvenance(b.Provenance))
	}
	for _, m := range s.Meters {
		c.MappingProvenance = append(c.MappingProvenance, projectProvenance(m.Provenance), projectProvenance(m.UnitProvenance))
	}
	totals := map[string]*resultCohort{}
	estimates := map[string]estimateCohort{}
	for _, x := range e.Cohorts {
		if err := r.row(); err != nil {
			return c, err
		}
		if err := r.key(); err != nil {
			return c, err
		}
		v := resultFromEstimate(x)
		totals[keyID(x.Key)] = &v
		estimates[keyID(x.Key)] = x
	}
	allPrimaryZero := true
	if deliveryName != "" {
		a, err := admit(r, deliveryName, s)
		if err != nil {
			return c, err
		}
		c.RevisionHash = a.revision
		c.Partition = a.Partition
		c.MappingProvenance = append(c.MappingProvenance, projectProvenance(a.Provenance))
		if a.Maturity == "provisional" {
			c.Flags = append(c.Flags, "provisional")
		}
		c.BillingState = "no-observed-row"
		lo, hi, _ := s.Interval.times()
		err = streamDelivery(r, a, func(b billingRow) error {
			c.Diagnostics["billing-rows"]++
			if b.lineType != "Usage" {
				typ := safeReference(b.lineType)
				if c.Residuals.ByLineType[typ] == nil {
					if err := r.key(); err != nil {
						return err
					}
					if len(c.Residuals.ByLineType) >= maxKeys {
						return fail("bound-exceeded")
					}
					c.Residuals.ByLineType[typ] = map[string]string{}
				}
				v := c.Residuals.ByLineType[typ]
				if c.Residuals.AdjustmentRows[typ] == nil {
					c.Residuals.AdjustmentRows[typ] = map[string]int64{}
				}
				if c.Residuals.AdjustmentRows[typ][b.currency] == 0 {
					if err := r.key(); err != nil {
						return err
					}
				}
				c.Residuals.AdjustmentRows[typ][b.currency]++
				if b.unblended == "" {
					c.Residuals.AdjustmentMissing[typ]++
				} else {
					if v[b.currency] == "" {
						v[b.currency] = "0"
					}
					sum, e := plus(v[b.currency], b.unblended)
					if e != nil {
						return e
					}
					v[b.currency] = sum
				}
				return nil
			}
			if !b.dated {
				return addResidual(r, &c, b, "interval-unsupported")
			}
			if !b.start.Before(hi) || !b.end.After(lo) {
				c.Residuals.OutsideRows++
				return nil
			}
			day := time.Date(b.start.Year(), b.start.Month(), b.start.Day(), 0, 0, 0, 0, time.UTC)
			if b.start.Before(lo) || b.end.After(hi) || b.end.After(day.AddDate(0, 0, 1)) {
				return addResidual(r, &c, b, "interval-unsupported")
			}
			if b.currency != "USD" {
				return addResidual(r, &c, b, "currency-mismatch")
			}
			binding, m, reason := mapping(s, b)
			if reason != "" {
				return addResidual(r, &c, b, reason)
			}
			k := key{Day: day.Format("2006-01-02"), Scope: binding.Label, dimensions: m.Dimensions, Currency: "USD"}
			id := keyID(k)
			v := totals[id]
			if v == nil {
				if err := r.key(); err != nil {
					return err
				}
				if len(totals) >= maxKeys {
					return fail("bound-exceeded")
				}
				zero := estimateCohort{Key: k, Tokens: map[string]*int64{}, Missing: map[string]int64{}, Pricing: pricing{KnownUSD: "0"}}
				v0 := resultFromEstimate(zero)
				v = &v0
				totals[id] = v
				c.Diagnostics["no-local-evidence"]++
			}
			if local, ok := estimates[id]; ok && local.Pricing.Reasons["cache-write-ttl-mismatch"] > 0 {
				return addResidual(r, &c, b, "cache-write-ttl-mismatch")
			}
			c.BillingState = "observed"
			// Zero is observed row evidence, not a missing or offsetting subtotal.
			if b.unblended == "" {
				allPrimaryZero = false
			} else {
				amount, err := decimal(b.unblended)
				if err != nil {
					return err
				}
				if amount.Sign() != 0 {
					allPrimaryZero = false
				}
			}
			channel := v.Meter[m.Meter]
			q := ""
			if b.quantity != "" {
				var err error
				q, err = normalizedTokens(b.quantity, m.TokenMultiplier)
				if err != nil {
					return err
				}
				sum, err := boundedTokenSum(channel.BilledKnown, q)
				if err != nil {
					return err
				}
				channel.BilledKnown = sum
				channel.Rows++
			} else {
				channel.Rows++
				channel.Missing++
			}
			v.Meter[m.Meter] = channel
			for _, entry := range []struct {
				c *amountChannel
				s string
			}{{&v.Unblended, b.unblended}, {&v.Public, b.public}, {&v.Net, b.net}} {
				if err := addChannel(entry.c, entry.s); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return c, err
		}
	}
	ids := []string{}
	for id := range totals {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		v := totals[id]
		for _, m := range meterNames {
			ch := v.Meter[m]
			finishChannel(&ch)
			v.Meter[m] = ch
		}
		finishChannel(&v.Unblended)
		finishChannel(&v.Public)
		finishChannel(&v.Net)
		if deliveryName != "" && v.Unblended.Rows == 0 {
			v.Flags = append(v.Flags, "no-observed-row")
			if x, ok := estimates[id]; ok {
				c.Residuals.UnmatchedEstimate = append(c.Residuals.UnmatchedEstimate, x)
			}
		}
		if v.Unblended.Missing > 0 || v.Unblended.EstimateComplete == nil {
			v.Flags = append(v.Flags, "partial")
		}
		c.Cohorts = append(c.Cohorts, *v)
	}
	if c.BillingState == "observed" && allPrimaryZero {
		c.BillingState = "zero"
	}
	sort.Slice(c.Residuals.UnmatchedBilling, func(i, j int) bool {
		a, b := c.Residuals.UnmatchedBilling[i], c.Residuals.UnmatchedBilling[j]
		return a.Reason+a.Currency < b.Reason+b.Currency
	})
	if priorName != "" {
		var p comparison
		ph, err := r.json(priorName, maxBytes, &p)
		if err != nil {
			return c, err
		}
		if p.SourcePrecision != c.SourcePrecision || p.CoverageComplete || p.InvoiceCoverageComplete || p.Version != 1 || p.Kind != c.Kind || p.EstimateHash != eh || p.ScopeHash != sh || p.Interval != c.Interval || p.Partition != c.Partition || !hashPattern.MatchString(p.RevisionHash) || p.CostBasis != c.CostBasis {
			return c, fail("invalid-schema")
		}
		change := &revisionChange{PriorReceiptHash: ph, PriorRevisionHash: p.RevisionHash, CurrentRevisionHash: c.RevisionHash, DeltaChanges: map[string]*string{}}
		old := map[string]resultCohort{}
		for _, v := range p.Cohorts {
			if !validDimensions(v.Key.dimensions) || !label(v.Key.Scope) || v.Key.Currency != "USD" {
				return c, fail("invalid-schema")
			}
			for _, ch := range []amountChannel{v.Unblended, v.Public, v.Net} {
				for _, amount := range []*string{text(ch.EstimateKnown), text(ch.BilledKnown), ch.EstimateComplete, ch.BilledComplete, ch.KnownDelta, ch.CompleteDelta, ch.RelativeDelta} {
					if amount != nil {
						if _, err := decimal(*amount); err != nil {
							return c, err
						}
					}
				}
			}
			old[keyID(v.Key)] = v
		}
		for _, v := range c.Cohorts {
			previous, ok := old[keyID(v.Key)]
			for _, channel := range []struct {
				name string
				a, b *string
			}{{"unblended", v.Unblended.CompleteDelta, previous.Unblended.CompleteDelta}, {"public", v.Public.CompleteDelta, previous.Public.CompleteDelta}, {"net", v.Net.CompleteDelta, previous.Net.CompleteDelta}} {
				if err := r.key(); err != nil {
					return c, err
				}
				name := digest([]byte(keyID(v.Key))) + "." + channel.name
				if ok && channel.a != nil && channel.b != nil {
					change.DeltaChanges[name] = difference(*channel.a, *channel.b)
				} else {
					change.DeltaChanges[name] = nil
				}
			}
		}
		current := map[string]bool{}
		for _, v := range c.Cohorts {
			current[keyID(v.Key)] = true
		}
		for id := range old {
			if !current[id] {
				for _, name := range []string{"unblended", "public", "net"} {
					if err := r.key(); err != nil {
						return c, err
					}
					change.DeltaChanges[digest([]byte(id))+"."+name] = nil
				}
			}
		}
		c.RevisionChange = change
		if p.RevisionHash != c.RevisionHash {
			c.Flags = append(c.Flags, "revised")
		}
	}
	return c, nil
}

func projectCounts(input map[string]int64, code func(string) string) (map[string]int64, error) {
	out := map[string]int64{}
	for k, n := range input {
		if n < 0 {
			return nil, fail("invalid-schema")
		}
		key := code(k)
		v, err := addInteger(out[key], n)
		if err != nil {
			return nil, err
		}
		out[key] = v
	}
	return out, nil
}
func projectEstimate(e *estimate) error {
	var err error
	e.Cache.Phase = phase(e.Cache.Phase)
	e.Cache.Diagnostics, err = projectCounts(e.Cache.Diagnostics, diagnostic)
	if err != nil {
		return err
	}
	e.Diagnostics, err = projectCounts(e.Diagnostics, diagnostic)
	if err != nil {
		return err
	}
	e.Nonadditive.RoleCounts, err = projectCounts(e.Nonadditive.RoleCounts, func(s string) string {
		switch s {
		case "independent-operation", "summary", "diagnostic":
			return s
		}
		return "other"
	})
	if err != nil {
		return err
	}
	if _, err = decimal(e.Nonadditive.ClientKnownUSD); err != nil {
		return err
	}
	if e.Nonadditive.ClientMissing < 0 || e.UndatedRows < 0 || e.OutsideRows < 0 {
		return fail("invalid-schema")
	}
	for i := range e.Cohorts {
		c := &e.Cohorts[i]
		p := &c.Pricing
		for _, n := range []int64{p.Priced, p.Unpriced, p.Excluded, p.ZeroUsage, p.UnpricedTokens} {
			if n < 0 {
				return fail("invalid-schema")
			}
		}
		p.Reasons, err = projectCounts(p.Reasons, diagnostic)
		if err != nil {
			return err
		}
		for i := range p.Provenance {
			pr := &p.Provenance[i]
			pr.Assumptions, err = projectCounts(pr.Assumptions, diagnostic)
			if err != nil {
				return err
			}
			if pr.TokenMismatch < 0 || pr.Observations < 0 {
				return fail("invalid-schema")
			}
			for _, m := range meterNames {
				if pr.PriceTokens[m] != nil && *pr.PriceTokens[m] < 0 || pr.PriceTokenMissing[m] < 0 {
					return fail("invalid-schema")
				}
			}
		}
	}
	for i := range e.UnmatchedSelected {
		v := &e.UnmatchedSelected[i]
		v.Reason = diagnostic(v.Reason)
		if !label(v.Currency) || v.Rows < 0 || v.MissingPrice < 0 {
			return fail("invalid-schema")
		}
		if _, err := decimal(v.KnownUSD); err != nil {
			return err
		}
		tokens := map[string]*int64{}
		missing := map[string]int64{}
		for _, m := range meterNames {
			if v.Tokens[m] != nil && *v.Tokens[m] < 0 || v.Missing[m] < 0 {
				return fail("invalid-schema")
			}
			tokens[m] = v.Tokens[m]
			missing[m] = v.Missing[m]
		}
		v.Tokens = tokens
		v.Missing = missing
	}
	return nil
}
