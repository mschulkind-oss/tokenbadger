package usagev1

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

type demoFact struct {
	stamp         time.Time
	model         string
	excluded      bool
	input         int64
	output        int64
	cacheRead     int64
	cacheWrite    int64
	write5m       int64
	costMillisUSD int64 // in 1/1000ths of a USD (e.g., 12 == $0.012)
}

type demoWindowBounds struct {
	start time.Time
	end   time.Time
	date  string
}

// Demo is fabricated evidence only: no engine Open/Update, roots, cache or home reads.
func Demo(now time.Time) Snapshot {
	now = now.UTC()
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)

	makeBounds := func(start, end time.Time, date string) demoWindowBounds {
		// Truncate to whole seconds to match RFC3339 window boundary formatting.
		return demoWindowBounds{
			start: start.UTC().Truncate(time.Second),
			end:   end.UTC().Truncate(time.Second),
			date:  date,
		}
	}

	todayBounds := makeBounds(midnight, now, "")
	lastHourBounds := makeBounds(now.Add(-time.Hour), now, "")
	monthToDateBounds := makeBounds(time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC), now, "")
	allTimeBounds := makeBounds(time.Unix(0, 0).UTC(), midnight.AddDate(0, 0, 1), "")

	dailyBounds := make([]demoWindowBounds, 0, 7)
	for i := 6; i >= 0; i-- {
		begin := midnight.AddDate(0, 0, -i)
		end := begin.AddDate(0, 0, 1)
		if end.After(now) {
			end = now
		}
		dailyBounds = append(dailyBounds, makeBounds(begin, end, begin.Format("2006-01-02")))
	}

	makeFact := func(model string, excluded bool, stamp time.Time, input int64) demoFact {
		costMillis := int64(12)
		if excluded {
			costMillis = 0
		}
		return demoFact{
			stamp:         stamp,
			model:         model,
			excluded:      excluded,
			input:         input,
			output:        input / 4,
			cacheRead:     200,
			cacheWrite:    50,
			write5m:       50,
			costMillisUSD: costMillis,
		}
	}

	facts := make([]demoFact, 0, 8)
	for i := 6; i >= 1; i-- {
		facts = append(facts, makeFact(
			"synthetic-bedrock-model",
			false,
			midnight.AddDate(0, 0, -i).Add(12*time.Hour),
			int64(1000+i*200),
		))
	}

	stamp := now.Add(-time.Minute)
	if stamp.Before(midnight) {
		stamp = midnight
	}
	if stamp.Before(now) {
		facts = append(facts,
			makeFact("synthetic-bedrock-model", false, stamp, 4200),
			makeFact("synthetic-other-provider-model", true, stamp, 2800),
		)
	}

	snapshot := Initial("demo", "ready")
	snapshot.GeneratedAt = &now
	snapshot.Diagnostics = []Diagnostic{{Code: "history-demo-synthetic", Count: 1}}
	snapshot.Windows = &Windows{
		Today:       buildDemoWindow(todayBounds, facts),
		LastHour:    buildDemoWindow(lastHourBounds, facts),
		MonthToDate: buildDemoWindow(monthToDateBounds, facts),
		AllTime:     buildDemoWindow(allTimeBounds, facts),
	}
	snapshot.Daily = make([]Window, 0, len(dailyBounds))
	for _, bounds := range dailyBounds {
		snapshot.Daily = append(snapshot.Daily, buildDemoWindow(bounds, facts))
	}
	return snapshot
}

func buildDemoWindow(bounds demoWindowBounds, allFacts []demoFact) Window {
	selected := make([]demoFact, 0, len(allFacts))
	for _, f := range allFacts {
		if !f.stamp.Before(bounds.start) && f.stamp.Before(bounds.end) {
			selected = append(selected, f)
		}
	}

	byModelMap := make(map[string][]demoFact)
	for _, f := range selected {
		byModelMap[f.model] = append(byModelMap[f.model], f)
	}
	modelKeys := make([]string, 0, len(byModelMap))
	for k := range byModelMap {
		modelKeys = append(modelKeys, k)
	}
	sort.Strings(modelKeys)

	byModel := make([]Group, 0, len(modelKeys))
	for _, k := range modelKeys {
		groupFacts := byModelMap[k]
		byModel = append(byModel, Group{
			Key:      k,
			Name:     k,
			Observed: summarizeDemoObserved(groupFacts),
			Pricing:  summarizeDemoPricing(groupFacts),
		})
	}

	byAgent := []Group{}
	byWorkspace := []Group{}
	if len(selected) > 0 {
		obs := summarizeDemoObserved(selected)
		pri := summarizeDemoPricing(selected)
		byAgent = append(byAgent, Group{
			Key:      "pi",
			Name:     "Synthetic Pi",
			Observed: obs,
			Pricing:  pri,
		})
		byWorkspace = append(byWorkspace, Group{
			Key:      "synthetic-workspace",
			Name:     "Synthetic demonstration",
			Observed: obs,
			Pricing:  pri,
		})
	}

	return Window{
		Start:       bounds.start.Format(time.RFC3339),
		End:         bounds.end.Format(time.RFC3339),
		Date:        bounds.date,
		Observed:    summarizeDemoObserved(selected),
		Pricing:     summarizeDemoPricing(selected),
		ByModel:     byModel,
		ByAgent:     byAgent,
		ByWorkspace: byWorkspace,
	}
}

func summarizeDemoObserved(facts []demoFact) Observed {
	if len(facts) == 0 {
		return Observed{
			Events:  0,
			Tokens:  Tokens{},
			Missing: Missing{},
			Writes:  map[string]int64{},
		}
	}
	var input, output, cacheRead, cacheWrite, write5m int64
	for _, f := range facts {
		input += f.input
		output += f.output
		cacheRead += f.cacheRead
		cacheWrite += f.cacheWrite
		write5m += f.write5m
	}
	return Observed{
		Events: int64(len(facts)),
		Tokens: Tokens{
			Input:      &input,
			Output:     &output,
			CacheRead:  &cacheRead,
			CacheWrite: &cacheWrite,
		},
		Missing: Missing{},
		Writes:  map[string]int64{"5m": write5m},
	}
}

func summarizeDemoPricing(facts []demoFact) Pricing {
	var priced, excluded, costMillis int64
	for _, f := range facts {
		if f.excluded {
			excluded++
		} else {
			priced++
			costMillis += f.costMillisUSD
		}
	}
	knownUSD := formatDemoMillisUSD(costMillis)
	reasons := map[string]int64{}
	var costUSD *string
	partial := false
	if excluded > 0 {
		partial = true
		reasons["non-bedrock-provider"] = excluded
	} else {
		costCopy := knownUSD
		costUSD = &costCopy
	}
	return Pricing{
		Currency:       "USD",
		ListEstimate:   true,
		KnownCostUSD:   knownUSD,
		CostUSD:        costUSD,
		Partial:        partial,
		PricedEvents:   priced,
		ExcludedEvents: excluded,
		Reasons:        reasons,
	}
}

func formatDemoMillisUSD(millis int64) string {
	if millis <= 0 {
		return "0"
	}
	s := fmt.Sprintf("%d.%03d", millis/1000, millis%1000)
	s = strings.TrimRight(s, "0")
	s = strings.TrimRight(s, ".")
	return s
}
