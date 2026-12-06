package usage

import (
	"context"
	"time"

	"github.com/mschulkind-oss/bedrock-spend/bridge"
)

// Demo is fabricated evidence only: no engine Open/Update, roots, cache or home reads.
func Demo(now time.Time) Snapshot {
	now = now.UTC()
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	bounds := func(start, end time.Time) bridge.Window {
		return bridge.Window{Start: start.Format(time.RFC3339), End: end.Format(time.RFC3339)}
	}
	all := bounds(time.Unix(0, 0).UTC(), midnight.AddDate(0, 0, 1))
	report := bridge.Report{Today: bounds(midnight, now), LastHour: bounds(now.Add(-time.Hour), now), MonthToDate: bounds(time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC), now), DateRange: &all, Daily: []bridge.Window{}}
	for i := 6; i >= 0; i-- {
		begin := midnight.AddDate(0, 0, -i)
		end := begin.AddDate(0, 0, 1)
		if end.After(now) {
			end = now
		}
		w := bounds(begin, end)
		w.Date = begin.Format("2006-01-02")
		report.Daily = append(report.Daily, w)
	}
	integer := func(n int64) *int64 { return &n }
	makeFact := func(id, model, provider string, stamp time.Time, input int64) fact {
		tokens := bridge.Tokens{Input: integer(input), Output: integer(input / 4), CacheRead: integer(200), CacheWrite: integer(50), Writes: map[string]*int64{"5m": integer(50)}}
		price := bridge.Price{Status: "priced", KnownCostUSD: "0.012", CostUSD: func() *string { s := "0.012"; return &s }(), Tokens: &tokens}
		if provider == "excluded" {
			price = bridge.Price{Status: "excluded", KnownCostUSD: "0", Reasons: []string{"non-bedrock-provider"}}
		}
		return fact{event: bridge.Event{EventID: id}, tokens: tokens, price: &price, stamp: &stamp, model: identity{model, model}, agent: identity{"pi", "Synthetic Pi"}, workspace: identity{"synthetic-workspace", "Synthetic demonstration"}}
	}
	facts := []fact{}
	for i := 6; i >= 1; i-- {
		facts = append(facts, makeFact("synthetic-day-"+time.Duration(i).String(), "synthetic-bedrock-model", "priced", midnight.AddDate(0, 0, -i).Add(12*time.Hour), int64(1000+i*200)))
	}
	stamp := now.Add(-time.Minute)
	if stamp.Before(midnight) {
		stamp = midnight
	}
	if stamp.Before(now) {
		facts = append(facts, makeFact("synthetic-recent", "synthetic-bedrock-model", "priced", stamp, 4200), makeFact("synthetic-other", "synthetic-other-provider-model", "excluded", stamp, 2800))
	}
	snapshot, err := project(context.Background(), now, report, facts, diagnosticCounts{"history-demo-synthetic": 1})
	if err != nil {
		snapshot = Initial("demo", "unavailable")
		snapshot.Diagnostics = []Diagnostic{{Code: "history-demo-synthetic", Count: 1}}
	}
	snapshot.Mode = "demo"
	return snapshot
}
