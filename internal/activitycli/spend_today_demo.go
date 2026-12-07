package activitycli

import (
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/wire"
	quota "github.com/mschulkind-oss/tokenbadger/internal/quota/activity"
)

type demoSpendStream struct {
	workspace string
	model     string
	channel   string
	// Per-bucket base amounts across active hours (hours 7..16).
	billedUSDPerResp float64 // Bedrock or Copilot list USD per response
	planListPerResp  float64 // Claude plan list USD per response
	weeklyPerResp    float64 // Claude plan weekly % per response
	fiveHourPerResp  float64 // Claude plan 5h % per response
	hourlyWeights    []float64
}

// spendTodayDemoAnswer builds a deterministic, mathematically consistent
// todayAnswer for `tokenbadger spend today --demo` and README screenshots.
// Both the project and model series are aggregated from the exact same streams
// so totals, hourly sparklines, and response counts agree identically.
func spendTodayDemoAnswer(now time.Time, zone string, loc *time.Location) todayAnswer {
	if now.IsZero() {
		now = time.Now()
	}
	localNow := now.In(loc)
	// Anchor to at least 16:45 local so the BY HOUR sparkline is always populated
	// regardless of what hour of day --demo is invoked.
	asOf := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), 16, 45, 0, 0, loc)
	if localNow.After(asOf) {
		asOf = localNow.Truncate(time.Minute)
	}
	midnight := time.Date(asOf.Year(), asOf.Month(), asOf.Day(), 0, 0, 0, 0, loc)

	// Build 15-minute buckets from midnight through the current bucket containing asOf.
	bucketCount := int(asOf.Sub(midnight)/(15*time.Minute)) + 1
	if bucketCount < 1 {
		bucketCount = 1
	}
	buckets := make([]wire.BucketBound, bucketCount)
	for i := range bucketCount {
		s := midnight.Add(time.Duration(i) * 15 * time.Minute)
		e := s.Add(15 * time.Minute)
		state := ""
		if e.After(asOf) {
			state = "open"
		}
		buckets[i] = wire.BucketBound{
			Start: wire.Instant(s.UTC()),
			End:   wire.Instant(e.UTC()),
			State: state,
		}
	}

	// Hourly weights for hours 0..16 (17 hours): quiet overnight, morning ramp,
	// lunch dip at 12, strong afternoon sprint at 14..16.
	streams := []demoSpendStream{
		{
			workspace: "/workspace/acme-api", model: "claude-opus-4-6", channel: channelMetered,
			billedUSDPerResp: 0.42,
			hourlyWeights:    []float64{0, 0, 0, 0, 0, 0, 0, 0, 2, 5, 8, 6, 3, 7, 11, 14, 12},
		},
		{
			workspace: "/workspace/acme-api", model: "claude-opus-4-6", channel: channelPlan,
			planListPerResp: 0.38, weeklyPerResp: 0.085, fiveHourPerResp: 0.34,
			hourlyWeights: []float64{0, 0, 0, 0, 0, 0, 0, 0, 1, 3, 5, 4, 2, 5, 7, 9, 8},
		},
		{
			workspace: "/workspace/ledger-core", model: "claude-sonnet-4-6", channel: channelMetered,
			billedUSDPerResp: 0.14,
			hourlyWeights:    []float64{0, 0, 0, 0, 0, 0, 0, 1, 4, 9, 12, 10, 4, 8, 13, 15, 11},
		},
		{
			workspace: "/workspace/ledger-core", model: "gpt-5.3-codex", channel: channelCopilot,
			billedUSDPerResp: 0.09,
			hourlyWeights:    []float64{0, 0, 0, 0, 0, 0, 0, 0, 2, 5, 7, 6, 2, 6, 9, 10, 8},
		},
		{
			workspace: "/workspace/ledger-core", model: "claude-sonnet-4-6", channel: channelPlan,
			planListPerResp: 0.13, weeklyPerResp: 0.032, fiveHourPerResp: 0.13,
			hourlyWeights: []float64{0, 0, 0, 0, 0, 0, 0, 0, 2, 4, 6, 5, 2, 4, 6, 8, 6},
		},
		{
			workspace: "/workspace/eval-harness", model: "claude-sonnet-4-6", channel: channelMetered,
			billedUSDPerResp: 0.11,
			hourlyWeights:    []float64{0, 0, 0, 0, 0, 0, 0, 0, 0, 2, 3, 2, 1, 6, 14, 18, 9},
		},
		{
			workspace: "/workspace/eval-harness", model: "claude-haiku-4-5", channel: channelMetered,
			billedUSDPerResp: 0.025,
			hourlyWeights:    []float64{0, 0, 0, 0, 0, 0, 0, 0, 1, 4, 6, 5, 2, 10, 22, 26, 14},
		},
		{
			workspace: "/workspace/web-studio", model: "gpt-5.3-codex", channel: channelCopilot,
			billedUSDPerResp: 0.085,
			hourlyWeights:    []float64{0, 0, 0, 0, 0, 0, 0, 0, 1, 3, 6, 8, 3, 5, 7, 8, 5},
		},
		{
			workspace: "/workspace/web-studio", model: "claude-sonnet-4-6", channel: channelPlan,
			planListPerResp: 0.12, weeklyPerResp: 0.028, fiveHourPerResp: 0.11,
			hourlyWeights: []float64{0, 0, 0, 0, 0, 0, 0, 0, 1, 2, 4, 5, 2, 4, 5, 6, 4},
		},
		{
			workspace: "/workspace/infra-deploy", model: "gpt-5.1-codex", channel: channelCopilot,
			billedUSDPerResp: 0.06,
			hourlyWeights:    []float64{0, 0, 0, 0, 0, 0, 0, 1, 2, 3, 4, 2, 1, 2, 3, 4, 3},
		},
		{
			workspace: "/workspace/infra-deploy", model: "claude-haiku-4-5", channel: channelPlan,
			planListPerResp: 0.022, weeklyPerResp: 0.008, fiveHourPerResp: 0.032,
			hourlyWeights: []float64{0, 0, 0, 0, 0, 0, 0, 0, 2, 3, 4, 3, 1, 3, 5, 6, 4},
		},
	}

	type acc struct {
		keys     []string
		billed   []float64
		planList []float64
		weekly   []float64
		fiveHour []float64
		resps    []int64
		subResps []int64
	}

	addTo := func(m map[string]*acc, key1, key2 string, bucketIdx int, resps int64, billed, planList, weekly, fiveHour float64, isSub bool) {
		k := key1 + "\x00" + key2
		a := m[k]
		if a == nil {
			a = &acc{
				keys:     []string{key1, key2},
				billed:   make([]float64, bucketCount),
				planList: make([]float64, bucketCount),
				weekly:   make([]float64, bucketCount),
				fiveHour: make([]float64, bucketCount),
				resps:    make([]int64, bucketCount),
				subResps: make([]int64, bucketCount),
			}
			m[k] = a
		}
		if isSub {
			a.subResps[bucketIdx] += resps
		} else {
			a.resps[bucketIdx] += resps
		}
		a.billed[bucketIdx] += billed
		a.planList[bucketIdx] += planList
		a.weekly[bucketIdx] += weekly
		a.fiveHour[bucketIdx] += fiveHour
	}

	projMap := map[string]*acc{}
	modelMap := map[string]*acc{}

	for _, s := range streams {
		isSub := s.channel != channelMetered
		for bi, b := range buckets {
			hour := time.Time(b.Start).In(loc).Hour()
			if hour >= len(s.hourlyWeights) {
				continue
			}
			hw := s.hourlyWeights[hour]
			if hw <= 0 {
				continue
			}
			// Split each hour's activity across its four 15-minute buckets deterministically.
			qtr := bi % 4
			qtrScale := [4]float64{0.22, 0.28, 0.27, 0.23}[qtr]
			resps := int64(math.Round(hw * qtrScale * 2.0))
			if resps == 0 && qtr == 1 {
				resps = 1
			}
			if resps == 0 {
				continue
			}
			billed := float64(resps) * s.billedUSDPerResp
			planList := float64(resps) * s.planListPerResp
			weekly := float64(resps) * s.weeklyPerResp
			fiveHour := float64(resps) * s.fiveHourPerResp

			addTo(projMap, s.workspace, s.channel, bi, resps, billed, planList, weekly, fiveHour, isSub)
			addTo(modelMap, s.model, s.channel, bi, resps, billed, planList, weekly, fiveHour, isSub)
		}
	}

	toGroups := func(m map[string]*acc) []wire.SeriesGroup {
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		groups := make([]wire.SeriesGroup, 0, len(keys))
		for _, k := range keys {
			a := m[k]
			billedStr := make([]string, bucketCount)
			planStr := make([]string, bucketCount)
			for i := range bucketCount {
				if a.billed[i] > 0 {
					billedStr[i] = fmt.Sprintf("%.6f", a.billed[i])
				} else {
					billedStr[i] = "0"
				}
				if a.planList[i] > 0 {
					planStr[i] = fmt.Sprintf("%.6f", a.planList[i])
				} else {
					planStr[i] = "0"
				}
			}
			groups = append(groups, wire.SeriesGroup{
				Key:  a.keys[0] + " | " + a.keys[1],
				Keys: a.keys,
				Columns: &wire.SeriesColumns{
					Responses:                   a.resps,
					SubscriptionResponses:       a.subResps,
					BilledCostUSD:               billedStr,
					SubscriptionPlanListUSD:     planStr,
					SubscriptionWeeklyPercent:   a.weekly,
					SubscriptionFiveHourPercent: a.fiveHour,
				},
			})
		}
		return groups
	}

	lastCommit := wire.Instant(asOf.UTC())
	header := wire.Header{
		GeneratedAt: wire.Instant(asOf.UTC()),
		Generation:  42,
		Coverage: wire.Coverage{
			Statement: "demo mode · synthetic data (no local ledger or credentials read)",
		},
	}

	projects := wire.Series{
		Header:       header,
		Bucket:       "15min",
		Timezone:     zone,
		GroupBy:      "workspace,channel",
		Layout:       "columns",
		LastCommitAt: &lastCommit,
		Buckets:      buckets,
		Groups:       toGroups(projMap),
	}
	models := wire.Series{
		Header:       header,
		Bucket:       "15min",
		Timezone:     zone,
		GroupBy:      "model,channel",
		Layout:       "columns",
		LastCommitAt: &lastCommit,
		Buckets:      buckets,
		Groups:       toGroups(modelMap),
	}

	fivePct := 58.0
	weekPct := 41.0
	fiveReset := asOf.Add(2*time.Hour + 15*time.Minute).Truncate(5 * time.Minute).UTC()
	weekReset := asOf.Add(4*24*time.Hour + 15*time.Minute).Truncate(time.Hour).UTC()
	obsAt := asOf.Add(-1 * time.Minute).UTC()

	readings := quota.Snapshot{
		SchemaVersion: quota.SchemaVersion,
		Mode:          "demo",
		Status:        "ready",
		GeneratedAt:   asOf.UTC(),
		Accounts: []quota.Account{
			{
				Provider:     "claude",
				AccountKey:   "demo-claude",
				AccountLabel: "Claude Max",
				Current: &quota.Observation{
					Provider:     "claude",
					AccountLabel: "Claude Max",
					ObservedAt:   obsAt,
					Status:       "ok",
					Windows: []quota.Window{
						{ID: "five_hour", Label: "Five-hour", UtilizationPercent: &fivePct, ResetsAt: &fiveReset},
						{ID: "seven_day", Label: "Weekly", UtilizationPercent: &weekPct, ResetsAt: &weekReset},
					},
				},
			},
		},
	}

	return todayAnswer{
		projects: projects,
		models:   models,
		readings: readings,
		settled:  true,
	}
}
