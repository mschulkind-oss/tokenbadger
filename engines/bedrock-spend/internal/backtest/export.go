package backtest

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"github.com/mschulkind-oss/bedrock-spend/internal/spend"
	"io"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"sort"
)

func stringValue(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
func eventTokens(v spend.Tokens) map[string]*int64 {
	return map[string]*int64{"input": v.Input, "output": v.Output, "cacheRead": v.CacheRead, "cacheWrite": v.CacheWrite}
}
func addInteger(a, b int64) (int64, error) {
	if b < 0 || a > math.MaxInt64-b {
		return 0, fail("bound-exceeded")
	}
	return a + b, nil
}
func diagnostic(s string) string {
	switch s {
	case "user-assumption:provider", "user-assumption:model", "user-assumption:route", "user-assumption:tier", "tier-inferred-standard-only", "cache-ttl-inferred-single-supported-duration", "cache-ttl-inferred-non-1h-supported-duration", "standard-context-band", "long-context-entire-request", "not-historical-spend-current-rate-reprice", "effective-start-unverified-list-estimate", "rate-confidence-medium", "route-rate-confidence-medium", "ambiguous-mapping", "conflicting-mapping", "billing-rows", "no-local-evidence", "stale-source", "timestamp-unknown", "unknown-model", "missing-token-count", "invalid-token-count", "unsupported-provider", "independent-non-additive", "token-evidence-mismatch", "cache-write-ttl-mismatch", "unmatchable-mapping", "excluded", "unpriced", "partial", "incomplete", "currency-mismatch", "zero-usage", "invalid-schema":
		return s
	}
	return "other"
}
func phase(s string) string {
	switch s {
	case "complete", "uninitialized", "incomplete", "running", "failed":
		return s
	}
	return "other"
}
func noSidecars(r *inputs, name string) error {
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		_, e := r.root.Lstat(name + suffix)
		if e == nil {
			return fail("database-sidecar")
		}
		if !os.IsNotExist(e) {
			return fail("input-unavailable")
		}
	}
	return nil
}
func export(r *inputs, name string, s scope, sh string) (estimate, error) {
	e := estimate{UnmatchedSelected: []unmatchedLocal{}, document: document{1, "offline-billing-estimate"}, Interval: s.Interval, Cutoff: s.Interval.End, Source: estimateSource{ScopeHash: sh, ClosedAcknowledged: true, Integrity: "ok"}, Cohorts: []estimateCohort{}, Diagnostics: map[string]int64{}, Nonadditive: nonadditive{RoleCounts: map[string]int64{}, ClientKnownUSD: "0"}, Cache: cacheReceipt{Diagnostics: map[string]int64{}}}
	if err := noSidecars(r, name); err != nil {
		return e, err
	}
	f, err := r.open(name)
	if err != nil {
		return e, err
	}
	defer f.Close()
	hash := sha256.New()
	if _, err = io.Copy(hash, &contextReader{ctx: r.ctx, r: f}); err != nil {
		return e, fail("input-unavailable")
	}
	e.Source.DatabaseHash = fmt.Sprintf("%x", hash.Sum(nil))
	id := r.identities[name]
	id.database = true
	id.hash = e.Source.DatabaseHash
	r.identities[name] = id
	path := filepath.Join(r.root.Name(), name)
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro"}).String())
	if err != nil {
		return e, fail("integrity-failed")
	}
	db.SetMaxOpenConns(1)
	var integrity string
	err = db.QueryRowContext(r.ctx, "PRAGMA integrity_check").Scan(&integrity)
	if err == nil && integrity == "ok" {
		err = preflightUsage(r, db, s)
	}
	closeErr := db.Close()
	if err != nil || closeErr != nil || integrity != "ok" {
		if safe, ok := err.(safeError); ok {
			return e, safe
		}
		return e, fail("integrity-failed")
	}
	if err = noSidecars(r, name); err != nil {
		return e, err
	}
	engine, err := spend.OpenReadOnly(r.ctx, path)
	if err != nil {
		return e, fail("invalid-schema")
	}
	defer engine.Close()
	state, err := engine.CacheState(r.ctx)
	if err != nil {
		return e, fail("invalid-schema")
	}
	e.Cache.Phase = phase(state.Phase)
	e.Cache.Complete = state.Complete
	for _, d := range state.Diagnostics {
		e.Cache.Diagnostics[diagnostic(d.Code)] += max(1, d.Count)
	}
	lo, hi, _ := s.Interval.times()
	cohorts := map[string]*estimateCohort{}
	err = engine.VisitUsage(r.ctx, spend.UsageQuery{ScopeRestricted: true, WorkspaceRoots: s.LocalScope.WorkspaceRoots, NativeRoots: s.LocalScope.NativeRoots}, func(row spend.UsageRow) error {
		if r.ctx.Err() != nil {
			return fail("canceled")
		}
		raw, err := json.Marshal(row)
		if err != nil {
			return fail("invalid-schema")
		}
		if len(raw) > maxRecord {
			return fail("bound-exceeded")
		}
		tokens := eventTokens(row.Event.Tokens)
		for _, v := range tokens {
			if v != nil && *v < 0 {
				return fail("invalid-schema")
			}
		}
		for _, v := range row.Event.Tokens.Writes {
			if v != nil && *v < 0 {
				return fail("invalid-schema")
			}
		}
		if row.Event.Timestamp == nil {
			e.UndatedRows++
			return nil
		}
		stamp, err := timeParse(*row.Event.Timestamp)
		if err != nil {
			e.UndatedRows++
			return nil
		}
		if stamp.Before(lo) || !stamp.Before(hi) {
			e.OutsideRows++
			return nil
		}
		for _, warn := range row.Event.Warnings {
			e.Diagnostics[diagnostic(warn)]++
		}
		if row.ClientCostUSD == nil {
			e.Nonadditive.ClientMissing++
		} else {
			sum, err := plus(e.Nonadditive.ClientKnownUSD, *row.ClientCostUSD)
			if err != nil {
				return err
			}
			e.Nonadditive.ClientKnownUSD = sum
		}
		if row.EvidenceRole != "selected-response" {
			role := row.EvidenceRole
			switch role {
			case "independent-operation", "summary", "diagnostic":
			default:
				role = "other"
			}
			e.Nonadditive.RoleCounts[role]++
			return nil
		}
		local := localSelector{Provider: stringValue(row.Event.Provider), Model: stringValue(row.Event.Model), Route: stringValue(row.Event.Route), Tier: stringValue(row.Event.Tier)}
		var bind *binding
		for i := range s.Bindings {
			b := &s.Bindings[i]
			if b.Local == local {
				if bind != nil {
					e.Diagnostics["ambiguous-mapping"]++
					return addUnmatchedLocal(r, &e, row, "ambiguous-mapping")
				}
				bind = b
			}
		}
		if bind == nil || !validDimensions(bind.Dimensions) {
			e.Diagnostics["unmatchable-mapping"]++
			return addUnmatchedLocal(r, &e, row, "unmatchable-mapping")
		}
		if row.Event.Route != nil && *row.Event.Route != bind.Dimensions.Route {
			e.Diagnostics["conflicting-mapping"]++
			return addUnmatchedLocal(r, &e, row, "conflicting-mapping")
		}
		for _, observed := range []*string{row.Event.Tier, row.Event.TierObserved, row.Event.TierResolved} {
			if observed != nil && *observed != "" && *observed != bind.Dimensions.Tier {
				e.Diagnostics["conflicting-mapping"]++
				return addUnmatchedLocal(r, &e, row, "conflicting-mapping")
			}
		}
		// Observed pricing dimensions must not be erased by an operator declaration.
		for name, want := range map[string]string{"provider": bind.Local.Provider, "model": bind.Dimensions.Model, "route": bind.Dimensions.Route, "tier": bind.Dimensions.Tier} {
			if observed, ok := row.Price.Selection[name].(string); ok && observed != "" && observed != want {
				e.Diagnostics["conflicting-mapping"]++
				return addUnmatchedLocal(r, &e, row, "conflicting-mapping")
			}
		}
		k := key{Day: stamp.Format("2006-01-02"), Scope: bind.Label, dimensions: bind.Dimensions, Currency: "USD"}
		id := keyID(k)
		c := cohorts[id]
		if c == nil {
			if err := r.key(); err != nil {
				return err
			}
			if len(cohorts) >= maxKeys {
				return fail("bound-exceeded")
			}
			c = &estimateCohort{Key: k, Tokens: map[string]*int64{}, Missing: map[string]int64{}, Pricing: pricing{KnownUSD: "0", CompleteUSD: text("0"), Reasons: map[string]int64{}, Provenance: []priceProvenance{}}}
			for _, m := range meterNames {
				c.Missing[m] = 0
				c.Tokens[m] = nil
			}
			cohorts[id] = c
		}
		for _, m := range meterNames {
			v := tokens[m]
			if v == nil {
				c.Missing[m]++
				continue
			}
			var n int64
			if c.Tokens[m] != nil {
				n = *c.Tokens[m]
			}
			n, err = addInteger(n, *v)
			if err != nil {
				return err
			}
			c.Tokens[m] = &n
		}
		p := row.Price
		strict := p.Currency == "USD" && p.ListEstimate
		known := "0"
		if strict {
			known = p.KnownCostUSD
		}
		if known == "" {
			return fail("invalid-schema")
		}
		sum, err := plus(c.Pricing.KnownUSD, known)
		if err != nil {
			return err
		}
		c.Pricing.KnownUSD = sum
		if strict && p.CostUSD != nil {
			if _, err = decimal(*p.CostUSD); err != nil {
				return err
			}
			if p.Status == "zero-usage" {
				c.Pricing.ZeroUsage++
			} else {
				c.Pricing.Priced++
			}
		} else {
			c.Pricing.Partial = true
			if p.Status == "excluded" {
				c.Pricing.Excluded++
			} else {
				c.Pricing.Unpriced++
			}
		}
		for _, reason := range p.Reasons {
			c.Pricing.Reasons[diagnostic(reason)]++
		}
		c.Pricing.UnpricedTokens, err = addInteger(c.Pricing.UnpricedTokens, p.UnpricedTokens)
		if err != nil {
			return err
		}
		provenance := priceProvenance{CatalogRevision: safeReference(p.CatalogRevision), Mode: safeReference(p.Mode), RateID: safeReference(stringValue(p.RateID)), RateSource: safeReference(stringValue(p.RateSource)), Assumptions: map[string]int64{}, Observations: 1, PriceTokens: map[string]*int64{}, PriceTokenMissing: map[string]int64{}}
		for _, m := range meterNames {
			provenance.PriceTokens[m] = nil
			provenance.PriceTokenMissing[m] = 0
			if p.Tokens == nil || eventTokens(*p.Tokens)[m] == nil {
				provenance.PriceTokenMissing[m] = 1
			} else {
				v := *eventTokens(*p.Tokens)[m]
				if v < 0 {
					return fail("invalid-schema")
				}
				provenance.PriceTokens[m] = &v
			}
		}
		for _, note := range p.Notes {
			provenance.Assumptions[diagnostic(note)]++
		}
		if p.Tokens != nil {
			a, _ := json.Marshal(row.Event.Tokens)
			b, _ := json.Marshal(*p.Tokens)
			if string(a) != string(b) {
				provenance.TokenMismatch = 1
				c.Pricing.Reasons["token-evidence-mismatch"]++
				e.Diagnostics["token-evidence-mismatch"]++
			}
		}
		// Cache-write buckets refine, rather than duplicate, the parent counter.
		if tokens["cacheWrite"] != nil && *tokens["cacheWrite"] > 0 {
			ttl := ""
			for _, m := range s.Meters {
				if m.Dimensions == bind.Dimensions && m.Meter == "cacheWrite" && m.CacheWriteTTL != nil {
					if ttl != "" && ttl != *m.CacheWriteTTL {
						ttl = "ambiguous"
						break
					}
					ttl = *m.CacheWriteTTL
				}
			}
			for name, count := range row.Event.Tokens.Writes {
				if count != nil && *count > 0 && name != ttl {
					c.Pricing.Reasons["cache-write-ttl-mismatch"]++
					c.Pricing.Partial = true
				}
			}
			if ttl == "" || row.Event.Tokens.Writes[ttl] == nil {
				c.Pricing.Reasons["cache-write-ttl-mismatch"]++
				c.Pricing.Partial = true
			}
		}
		found := false
		for i := range c.Pricing.Provenance {
			v := &c.Pricing.Provenance[i]
			if v.CatalogRevision == provenance.CatalogRevision && v.Mode == provenance.Mode && v.RateID == provenance.RateID && v.RateSource == provenance.RateSource {
				v.TokenMismatch += provenance.TokenMismatch
				v.Observations++
				for _, m := range meterNames {
					v.PriceTokenMissing[m] += provenance.PriceTokenMissing[m]
					if value := provenance.PriceTokens[m]; value != nil {
						var n int64
						if v.PriceTokens[m] != nil {
							n = *v.PriceTokens[m]
						}
						n, err = addInteger(n, *value)
						if err != nil {
							return err
						}
						v.PriceTokens[m] = &n
					}
				}
				for k, n := range provenance.Assumptions {
					v.Assumptions[k] += n
				}
				found = true
				break
			}
		}
		if !found {
			if err := r.key(); err != nil {
				return err
			}
			if len(c.Pricing.Provenance) >= maxKeys {
				return fail("bound-exceeded")
			}
			c.Pricing.Provenance = append(c.Pricing.Provenance, provenance)
		}
		if c.Pricing.Partial {
			c.Pricing.CompleteUSD = nil
		} else {
			c.Pricing.CompleteUSD = text(c.Pricing.KnownUSD)
		}
		return nil
	})
	if err != nil {
		if safe, ok := err.(safeError); ok {
			return e, safe
		}
		if r.ctx.Err() != nil {
			return e, fail("canceled")
		}
		return e, fail("invalid-schema")
	}
	if err = engine.Close(); err != nil {
		return e, fail("input-unavailable")
	}
	if err = noSidecars(r, name); err != nil {
		return e, err
	}
	if err = r.verify(); err != nil {
		return e, err
	}
	keys := []string{}
	for id := range cohorts {
		keys = append(keys, id)
	}
	sort.Strings(keys)
	for _, id := range keys {
		c := cohorts[id]
		sort.Slice(c.Pricing.Provenance, func(i, j int) bool {
			a, b := c.Pricing.Provenance[i], c.Pricing.Provenance[j]
			return a.CatalogRevision+a.Mode+a.RateID+a.RateSource < b.CatalogRevision+b.Mode+b.RateID+b.RateSource
		})
		e.Cohorts = append(e.Cohorts, *c)
	}
	return e, nil
}

func addUnmatchedLocal(r *inputs, e *estimate, row spend.UsageRow, reason string) error {
	currency := row.Price.Currency
	if !label(currency) {
		currency = "unknown"
	}
	index := -1
	for i := range e.UnmatchedSelected {
		v := e.UnmatchedSelected[i]
		if v.Reason == reason && v.Currency == currency {
			index = i
			break
		}
	}
	if index < 0 {
		if err := r.key(); err != nil {
			return err
		}
		index = len(e.UnmatchedSelected)
		e.UnmatchedSelected = append(e.UnmatchedSelected, unmatchedLocal{Reason: reason, Currency: currency, KnownUSD: "0", Tokens: map[string]*int64{}, Missing: map[string]int64{}})
	}
	v := &e.UnmatchedSelected[index]
	v.Rows++
	if row.Price.Currency == "USD" && row.Price.ListEstimate {
		sum, err := plus(v.KnownUSD, row.Price.KnownCostUSD)
		if err != nil {
			return err
		}
		v.KnownUSD = sum
		if row.Price.CostUSD == nil {
			v.MissingPrice++
		}
	} else {
		v.MissingPrice++
	}
	for _, m := range meterNames {
		value := eventTokens(row.Event.Tokens)[m]
		if value == nil {
			v.Missing[m]++
			continue
		}
		n := int64(0)
		if v.Tokens[m] != nil {
			n = *v.Tokens[m]
		}
		n, err := addInteger(n, *value)
		if err != nil {
			return err
		}
		v.Tokens[m] = &n
	}
	return nil
}
