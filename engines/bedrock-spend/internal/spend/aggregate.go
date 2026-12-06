package spend

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
)

type persistedSummary struct {
	Summary    Summary          `json:"summary"`
	NoteCounts map[string]int64 `json:"note_counts"`
}

func summaryJSON(s Summary) string { return encode(persistedSummary{s, s.NoteCounts}) }
func parseSummary(s string) (Summary, error) {
	var p persistedSummary
	if err := decode(s, &p); err != nil {
		return Summary{}, err
	}
	p.Summary.NoteCounts = p.NoteCounts
	return p.Summary, nil
}
func emptySummary() Summary {
	return Summary{Tokens: map[string]int64{"input": 0, "output": 0, "cache_read": 0, "cache_write": 0}, KnownCostUSD: "0", CostUSD: ptr("0"), UnpricedReasons: map[string]int64{}, Notes: []string{}, NoteCounts: map[string]int64{}}
}
func contribution(e Event, p Price) (Summary, error) {
	if p.Status != "excluded" && p.Tokens != nil {
		if _, err := tokenSum(*p.Tokens); err != nil {
			return Summary{}, err
		}
	}
	s := emptySummary()
	if b := p.BillingMetadata; b != nil {
		s.BillingEvidence = map[string]int64{"matched_requests": 1, "enriched_requests": 0, "bedrock_requests": 0, "non_bedrock_requests": 0, "unknown_requests": 0, "conflict_requests": 0, "stale_requests": 0}
		if b.Enriched {
			s.BillingEvidence["enriched_requests"] = 1
		}
		category := "unknown_requests"
		switch b.Status {
		case "conflict":
			category = "conflict_requests"
		case "stale":
			category = "stale_requests"
		case "resolved":
			if providerCategory(str(e.Provider)) == "amazon-bedrock" || (str(e.Provider) == "" && str(b.Provider) == "amazon-bedrock") {
				category = "bedrock_requests"
			} else {
				category = "non_bedrock_requests"
			}
		}
		s.BillingEvidence[category] = 1
	}
	if p.Status == "excluded" {
		s.ExcludedEvents++
		return s, nil
	}
	if p.Status == "zero-usage" {
		s.ZeroUsageEvents++
		return s, nil
	}
	s.Events = 1
	if p.Status == "priced" {
		s.PricedEvents++
	} else {
		s.UnpricedEvents++
	}
	s.KnownCostUSD = p.KnownCostUSD
	s.UnpricedTokens = p.UnpricedTokens
	if p.Tokens != nil {
		s.Tokens["input"] = val(p.Tokens.Input)
		s.Tokens["output"] = val(p.Tokens.Output)
		s.Tokens["cache_read"] = val(p.Tokens.CacheRead)
		s.Tokens["cache_write"] = val(p.Tokens.CacheWrite)
	}
	for _, r := range p.Reasons {
		s.UnpricedReasons[r]++
	}
	for _, n := range p.Notes {
		s.NoteCounts[n] = 1
	}
	for _, w := range e.Warnings {
		s.NoteCounts["history:"+w] = 1
		switch w {
		case "stale-source", "dedupe-unverified", "parent-session-inaccessible", "dedupe-copy-unverified", "snapshot-usage-conflict", "snapshot-metadata-conflict", "failed-or-aborted-response", "project-conflict":
			s.UnpricedReasons["history:"+w]++
		}
	}
	return s, nil
}
func mergeSummary(s *Summary, b Summary, sign int64) error {
	if sign != 1 && sign != -1 {
		return fmt.Errorf("invalid aggregate sign")
	}
	pairs := []struct {
		dst *int64
		v   int64
	}{{&s.Events, b.Events}, {&s.PricedEvents, b.PricedEvents}, {&s.UnpricedEvents, b.UnpricedEvents}, {&s.ExcludedEvents, b.ExcludedEvents}, {&s.ZeroUsageEvents, b.ZeroUsageEvents}, {&s.UnpricedTokens, b.UnpricedTokens}}
	for _, p := range pairs {
		v, err := checkedAdd(*p.dst, sign*p.v)
		if err != nil {
			return err
		}
		if v < 0 {
			return fmt.Errorf("negative aggregate count; transaction rolled back")
		}
		*p.dst = v
	}
	if len(b.BillingEvidence) > 0 {
		if s.BillingEvidence == nil {
			s.BillingEvidence = map[string]int64{}
		}
		for k, v := range b.BillingEvidence {
			n, err := checkedAdd(s.BillingEvidence[k], sign*v)
			if err != nil {
				return err
			}
			if n < 0 {
				return fmt.Errorf("negative billing evidence count")
			}
			s.BillingEvidence[k] = n
		}
		if s.BillingEvidence["matched_requests"] == 0 {
			s.BillingEvidence = nil
		}
	}
	s.KnownCostUSD = addMoney(s.KnownCostUSD, b.KnownCostUSD, sign)
	for k, v := range b.Tokens {
		n, err := checkedAdd(s.Tokens[k], sign*v)
		if err != nil {
			return err
		}
		if n < 0 {
			return fmt.Errorf("negative aggregate tokens; transaction rolled back")
		}
		s.Tokens[k] = n
	}
	for _, pair := range []struct{ dst, src map[string]int64 }{{s.UnpricedReasons, b.UnpricedReasons}, {s.NoteCounts, b.NoteCounts}} {
		for k, v := range pair.src {
			n, err := checkedAdd(pair.dst[k], sign*v)
			if err != nil {
				return err
			}
			if n < 0 {
				return fmt.Errorf("negative aggregate reference count; transaction rolled back")
			}
			if n == 0 {
				delete(pair.dst, k)
			} else {
				pair.dst[k] = n
			}
		}
	}
	return nil
}
func finishSummary(s Summary, coverage bool, undated int64) (Summary, error) {
	s.Partial = len(s.UnpricedReasons) > 0 || coverage || undated > 0
	s.CostUSD = ptr(s.KnownCostUSD)
	if s.Partial {
		s.CostUSD = nil
	}
	if coverage {
		n, err := checkedAdd(s.UnpricedReasons["source-coverage-warning"], 1)
		if err != nil {
			return Summary{}, err
		}
		s.UnpricedReasons["source-coverage-warning"] = n
	}
	if undated > 0 {
		n, err := checkedAdd(s.UnpricedReasons["undated-usage"], 1)
		if err != nil {
			return Summary{}, err
		}
		s.UnpricedReasons["undated-usage"] = n
	}
	s.Notes = []string{}
	for n, v := range s.NoteCounts {
		if v > 0 {
			s.Notes = append(s.Notes, n)
		}
	}
	sort.Strings(s.Notes)
	return s, nil
}

// Encode nullable dimensions losslessly: the display label '(unknown)' is not
// a filter value and must remain distinct from that literal observed model.
func storedDimension(p *string) string { return encode(p) }
func displayDimension(s string) string {
	var p *string
	if err := json.Unmarshal([]byte(s), &p); err != nil {
		panic(err)
	}
	return dim(p)
}
func dim(p *string) string {
	if str(p) == "" {
		return "(unknown)"
	}
	return *p
}
func minuteOf(micros int64) int64 {
	n := micros / 60000000
	if micros < 0 && micros%60000000 != 0 {
		n--
	}
	return n
}
func changeBin(ctx context.Context, tx sqlRunner, stamp int64, project, agent, model string, s Summary, sign int64) error {
	minute := minuteOf(stamp)
	if err := freezeBin(ctx, tx, minute, project, agent, model); err != nil {
		return err
	}
	var raw string
	bin := emptySummary()
	err := tx.QueryRowContext(ctx, "SELECT summary FROM minute_bins WHERE minute=? AND project=? AND agent=? AND model=?", minute, project, agent, model).Scan(&raw)
	if err == nil {
		bin, err = parseSummary(raw)
		if err != nil {
			return err
		}
	} else if err != sql.ErrNoRows {
		return err
	}
	if err = mergeSummary(&bin, s, sign); err != nil {
		return err
	}
	if bin.Events+bin.ExcludedEvents+bin.ZeroUsageEvents == 0 {
		_, err = tx.ExecContext(ctx, "DELETE FROM minute_bins WHERE minute=? AND project=? AND agent=? AND model=?", minute, project, agent, model)
		return err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO minute_bins VALUES(?,?,?,?,?) ON CONFLICT(minute,project,agent,model) DO UPDATE SET summary=excluded.summary", minute, project, agent, model, summaryJSON(bin))
	return err
}
func removePrice(ctx context.Context, tx sqlRunner, id string) error {
	if err := freezeRequest(ctx, tx, id); err != nil {
		return err
	}
	var stamp sql.NullInt64
	var project, agent, model, raw string
	err := tx.QueryRowContext(ctx, "SELECT stamp,project,agent,model,contribution FROM priced_requests WHERE id=?", id).Scan(&stamp, &project, &agent, &model, &raw)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	s, err := parseSummary(raw)
	if err != nil {
		return err
	}
	if stamp.Valid {
		if err = suspendedBinDelta(ctx, tx, id, stamp.Int64, project, agent, model, s, -1); err != nil {
			return err
		}
		if err = changeBin(ctx, tx, stamp.Int64, project, agent, model, s, -1); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, "DELETE FROM priced_requests WHERE id=?", id)
	return err
}
func storePrice(ctx context.Context, tx sqlRunner, e Event, p Price) error {
	s, err := contribution(e, p)
	if err != nil {
		return err
	}
	var stamp any
	if e.Timestamp != nil {
		t, err := parseTime(*e.Timestamp)
		if err != nil {
			return err
		}
		stamp = t.UnixMicro()
	}
	project, agent, model := storedDimension(e.Project), e.Agent, storedDimension(e.Model)
	if _, err := tx.ExecContext(ctx, "INSERT INTO priced_requests VALUES(?,?,?,?,?,?,?)", e.EventID, stamp, project, agent, model, encode(p), summaryJSON(s)); err != nil {
		return err
	}
	if stamp != nil {
		if err = suspendedBinDelta(ctx, tx, e.EventID, stamp.(int64), project, agent, model, s, 1); err != nil {
			return err
		}
		return changeBin(ctx, tx, stamp.(int64), project, agent, model, s, 1)
	}
	return nil
}
