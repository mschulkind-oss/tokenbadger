package localfixture

import (
	"fmt"
	"math"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
)

func f64(v float64) *float64  { return &v }
func strPtr(s string) *string { return &s }

// DemoSubscriptions returns configured subscription capacities that price
// every subscription-regime observation in DemoResult without unknown gaps.
func DemoSubscriptions(now time.Time) []pricing.Subscription {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	measured := now.UTC().Add(-7 * 24 * time.Hour).Truncate(time.Hour)
	claudeFee, claudeCap := 200.0, int64(640_000_000)
	codexFee, codexCap := 200.0, int64(720_000_000)
	geminiFee, geminiCap := 20.0, int64(350_000_000)
	return []pricing.Subscription{
		{
			Route:          "claude",
			FeeUSD:         &claudeFee,
			Period:         "30d",
			CapacityTokens: &claudeCap,
			Models:         []string{"claude-opus-4-6", "claude-sonnet-4-6", "claude-haiku-4-5"},
			MeasuredAt:     &measured,
		},
		{
			Route:          "anthropic",
			FeeUSD:         &claudeFee,
			Period:         "30d",
			CapacityTokens: &claudeCap,
			Models:         []string{"claude-opus-4-6", "claude-sonnet-4-6", "claude-haiku-4-5"},
			MeasuredAt:     &measured,
		},
		{
			Route:          "codex",
			FeeUSD:         &codexFee,
			Period:         "30d",
			CapacityTokens: &codexCap,
			Models:         []string{"gpt-5.3-codex", "gpt-5.1-codex"},
			MeasuredAt:     &measured,
		},
		{
			Route:          "gemini",
			FeeUSD:         &geminiFee,
			Period:         "30d",
			CapacityTokens: &geminiCap,
			Models:         []string{"gemini-2.5-pro", "gemini-2.5-flash"},
			MeasuredAt:     &measured,
		},
	}
}

type demoProfile struct {
	repo      string
	agent     string
	provider  string
	model     string
	metered   bool
	inPerM    float64
	outPerM   float64
	cachePerM float64
	baseIn    int64
	baseOut   int64
	baseCache int64
	baseWrite int64
	baseTTFT  float64
	baseTPS   float64
}

// DemoResult builds a deterministic, rich, multi-project synthetic local.Result
// anchored to now (spanning 32 days up to now-4m). It contains no personal
// paths or private repository names and exercises every dashboard surface:
// Brief (sparkline, trailing median delta, peak concurrency, events),
// Projects, Models (mix trend, efficiency ledger, provider choice),
// Coordination (multi-agent runs + paired SDK frames), and Cache (warm bands +
// a realistic cache-drop / compaction event).
func DemoResult(now time.Time) local.Result {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	end := now.UTC().Truncate(time.Minute)

	profiles := []demoProfile{
		{
			repo: "acme-api", agent: "claude", provider: "anthropic", model: "claude-opus-4-6",
			baseIn: 14_000, baseOut: 4_200, baseCache: 118_000, baseWrite: 6_500,
			baseTTFT: 980, baseTPS: 58,
		},
		{
			repo: "acme-api", agent: "pi", provider: "anthropic", model: "claude-sonnet-4-6",
			baseIn: 11_000, baseOut: 3_600, baseCache: 96_000, baseWrite: 4_800,
			baseTTFT: 620, baseTPS: 84,
		},
		{
			repo: "ledger-core", agent: "codex", provider: "codex", model: "gpt-5.3-codex",
			baseIn: 16_000, baseOut: 4_800, baseCache: 142_000, baseWrite: 3_200,
			baseTTFT: 740, baseTPS: 92,
		},
		{
			repo: "ledger-core", agent: "claude", provider: "anthropic", model: "claude-sonnet-4-6",
			baseIn: 9_500, baseOut: 2_900, baseCache: 88_000, baseWrite: 3_500,
			baseTTFT: 590, baseTPS: 86,
		},
		{
			repo: "web-studio", agent: "gemini", provider: "gemini", model: "gemini-2.5-pro",
			baseIn: 18_000, baseOut: 4_100, baseCache: 105_000, baseWrite: 5_200,
			baseTTFT: 810, baseTPS: 108,
		},
		{
			repo: "web-studio", agent: "pi", provider: "openrouter", model: "deepseek/deepseek-v4.1-flash:floor",
			metered: true, inPerM: 0.18, outPerM: 0.72, cachePerM: 0.018,
			baseIn: 22_000, baseOut: 5_400, baseCache: 76_000, baseWrite: 2_000,
			baseTTFT: 520, baseTPS: 132,
		},
		{
			repo: "eval-harness", agent: "pi", provider: "openrouter", model: "deepseek/deepseek-v4.1-flash:floor",
			metered: true, inPerM: 0.18, outPerM: 0.72, cachePerM: 0.018,
			baseIn: 32_000, baseOut: 6_800, baseCache: 112_000, baseWrite: 4_000,
			baseTTFT: 490, baseTPS: 138,
		},
		{
			repo: "eval-harness", agent: "pi", provider: "fireworks", model: "deepseek/deepseek-v4.1-flash",
			metered: true, inPerM: 0.24, outPerM: 0.96, cachePerM: 0.024,
			baseIn: 26_000, baseOut: 5_100, baseCache: 68_000, baseWrite: 3_100,
			baseTTFT: 410, baseTPS: 146,
		},
		{
			repo: "infra-deploy", agent: "codex", provider: "codex", model: "gpt-5.1-codex",
			baseIn: 10_500, baseOut: 2_600, baseCache: 72_000, baseWrite: 2_400,
			baseTTFT: 670, baseTPS: 96,
		},
	}

	var observations []local.Observation
	obsIdx := 0

	makeObs := func(ts time.Time, sess string, p demoProfile, inTok, outTok, cacheRead, cacheWrite int64, ttftMS, tps float64) local.Observation {
		obsIdx++
		reasoning := outTok / 5
		total := inTok + outTok + cacheRead + cacheWrite
		decodeMS := 0.0
		if tps > 0 {
			decodeMS = (float64(outTok) / tps) * 1000.0
		}
		waitMS := int64(math.Round(ttftMS))
		durMS := int64(math.Round(decodeMS))
		e2eMS := waitMS + durMS
		endUnixMS := ts.UnixMilli()
		startUnixMS := endUnixMS - e2eMS
		firstDeltaUnixMS := startUnixMS + waitMS

		var actualUSD *string
		if p.metered {
			usd := (float64(inTok)*p.inPerM + float64(outTok)*p.outPerM + float64(cacheRead)*p.cachePerM) / 1_000_000.0
			actualUSD = strPtr(fmt.Sprintf("%.6f", usd))
		}

		return local.Observation{
			IdentityKey: fmt.Sprintf("demo-obs-%05d", obsIdx),
			Disposition: "included",
			SourceKind:  "transcript",
			Grain:       "tokstats",
			Agent:       p.agent,
			Repo:        p.repo,
			Model:       p.model,
			Provider:    p.provider,
			Time:        ts.UTC(),
			ActualUSD:   actualUSD,
			Session:     sess,
			ID:          fmt.Sprintf("msg-%05d", obsIdx),
			Tokens: local.Tokens{
				Input:      tok(inTok),
				Output:     tok(outTok),
				CacheRead:  tok(cacheRead),
				CacheWrite: tok(cacheWrite),
				Reasoning:  tok(reasoning),
				Total:      tok(total),
			},
			Performance: &local.Performance{
				Schema:                1,
				Boundary:              "tokstats",
				Provenance:            "observed",
				TurnStartedAt:         i64(startUnixMS),
				AssistantStartedAt:    i64(startUnixMS + 40),
				FirstDeltaAt:          i64(firstDeltaUnixMS),
				LastDeltaAt:           i64(endUnixMS),
				EndedAt:               i64(endUnixMS),
				OutputTokens:          i64(outTok),
				DecodeSpanMS:          f64(decodeMS),
				DecodeRate:            f64(tps),
				TTFTMS:                f64(ttftMS),
				RequestToFirstDeltaMS: f64(ttftMS),
				TurnMS:                f64(float64(e2eMS)),
			},
			TokStats: &local.TokStats{
				Schema:            1,
				Boundary:          "tokstats",
				Provenance:        "observed",
				WaitMS:            i64(waitMS),
				E2EMS:             i64(e2eMS),
				DurationMS:        i64(durMS),
				RequestStartedAt:  i64(startUnixMS),
				ResponseStartedAt: i64(firstDeltaUnixMS),
				FirstDeltaAt:      i64(firstDeltaUnixMS),
				FirstDeltaMS:      f64(ttftMS),
			},
		}
	}

	// 1. Historical baseline: 35 prior days (daysAgo = 35 down to 1) so 7d, 30d,
	// and Brief's trailing-median comparison (>= 3 prior 7d windows) are rich and stable.
	for daysAgo := 35; daysAgo >= 1; daysAgo-- {
		dayBase := end.Add(-time.Duration(daysAgo) * 24 * time.Hour)
		// Gentle weekday/weekend modulation (deterministic from daysAgo).
		dayScale := 0.85 + 0.30*math.Abs(math.Sin(float64(daysAgo)*0.7))
		if daysAgo%7 == 0 {
			dayScale *= 0.65
		}
		for slot := 0; slot < 6; slot++ {
			p := profiles[(daysAgo*3+slot)%len(profiles)]
			// Spread across waking hours inside each 24h window.
			offsetMins := 90 + slot*210 + ((daysAgo * 17) % 45)
			sessStart := dayBase.Add(-time.Duration(24*60-offsetMins) * time.Minute)
			sessID := fmt.Sprintf("sess-%s-d%02d-%d", p.repo, daysAgo, slot)
			turns := 4
			if daysAgo <= 7 {
				turns = 5
			}
			for turn := 0; turn < turns; turn++ {
				ts := sessStart.Add(time.Duration(turn*4) * time.Minute)
				scale := dayScale * (0.9 + 0.08*float64(turn))
				inTok := int64(float64(p.baseIn) * scale)
				outTok := int64(float64(p.baseOut) * scale)
				cacheRead := int64(float64(p.baseCache) * scale)
				cacheWrite := int64(float64(p.baseWrite) * scale)
				if turn == 0 {
					// First turn of a session primes the cache.
					cacheWrite = cacheRead / 2
					cacheRead = cacheRead / 6
				}
				ttft := p.baseTTFT * (0.92 + 0.04*float64((daysAgo+turn)%5))
				tps := p.baseTPS * (0.95 + 0.03*float64((slot+turn)%4))
				observations = append(observations, makeObs(ts, sessID, p, inTok, outTok, cacheRead, cacheWrite, ttft, tps))
			}
		}
	}

	// 2. Last 24h (active sprint): dense hourly coverage, overlapping concurrent
	// sessions (peak concurrency = 4), a realistic cache-drop / compaction event,
	// and a multi-provider failover session so Brief's sparkline, concurrency card,
	// and ranked event feed are genuinely informative.
	sprintSpecs := []struct {
		sess      string
		profile   int
		startAgoM int // minutes before end
		turns     int
		stepM     int
		scale     float64
		dropTurn  int // >=0 triggers a cold-prefill cache drop at this turn
	}{
		{"sess-acme-auth-refactor", 0, 22*60 + 15, 7, 5, 1.35, -1},
		{"sess-ledger-reconcile", 2, 20*60 + 40, 6, 6, 1.25, -1},
		{"sess-studio-theme-polish", 4, 18*60 + 10, 6, 5, 1.15, -1},
		{"sess-eval-nightly", 6, 15*60 + 30, 8, 4, 1.40, -1},
		{"sess-infra-ci-cache", 8, 12*60 + 45, 5, 5, 1.10, -1},
		{"sess-acme-grpc-streaming", 1, 9*60 + 20, 7, 5, 1.30, -1},
		// Overlapping 4-way concurrent sprint in the last 6 hours:
		{"sess-acme-billing-v2", 0, 5*60 + 20, 9, 6, 1.55, 5}, // intentional compaction cache drop on turn 5
		{"sess-ledger-window-fix", 2, 5*60 + 10, 8, 6, 1.40, -1},
		{"sess-studio-chart-grid", 4, 5*60 + 0, 7, 6, 1.25, -1},
		{"sess-eval-sweep-live", 6, 4*60 + 50, 6, 5, 1.35, -1},
		// Recent turns in the last 90 minutes so `Last seen` and `8h` feel live:
		{"sess-acme-hotfix-pr", 0, 95, 6, 8, 1.45, -1},
		{"sess-ledger-audit-run", 3, 82, 5, 9, 1.20, -1},
		{"sess-studio-a11y-pass", 5, 64, 5, 7, 1.15, -1},
		{"sess-infra-rollout", 8, 38, 4, 7, 1.10, -1},
	}

	for _, sp := range sprintSpecs {
		p := profiles[sp.profile]
		sessStart := end.Add(-time.Duration(sp.startAgoM) * time.Minute)
		for turn := 0; turn < sp.turns; turn++ {
			ts := sessStart.Add(time.Duration(turn*sp.stepM) * time.Minute)
			if ts.After(end.Add(-3 * time.Minute)) {
				ts = end.Add(-3 * time.Minute)
			}
			inTok := int64(float64(p.baseIn) * sp.scale)
			outTok := int64(float64(p.baseOut) * sp.scale)
			cacheRead := int64(float64(p.baseCache) * sp.scale)
			cacheWrite := int64(float64(p.baseWrite) * sp.scale)
			ttft := p.baseTTFT
			tps := p.baseTPS

			if turn == 0 {
				cacheWrite = cacheRead / 2
				cacheRead = cacheRead / 5
			}
			// Intentional compaction / prefix-break cache drop on acme-api:
			if sp.dropTurn >= 0 && turn >= sp.dropTurn {
				inTok = 148_000
				cacheRead = 14_000
				cacheWrite = 92_000
				ttft = p.baseTTFT * 2.4
			}
			// Intentional multi-provider switch on sess-eval-sweep-live:
			tp := p
			if sp.sess == "sess-eval-sweep-live" && turn >= 3 {
				tp = profiles[7] // fireworks fallback
			}
			observations = append(observations, makeObs(ts, sp.sess, tp, inTok, outTok, cacheRead, cacheWrite, ttft, tps))
		}
	}

	// 3. Multi-agent Coordination runs + paired SDK frame observations.
	coordRuns := []struct {
		runKey   string
		repo     string
		model    string
		provider string
		sess     string
		startAgo time.Duration
		lanes    int
		laneCost float64
	}{
		{"run-acme-refactor", "acme-api", "claude-sonnet-4-6", "anthropic", "sess-acme-billing-v2", 5*time.Hour + 15*time.Minute, 4, 0.42},
		{"run-ledger-audit", "ledger-core", "gpt-5.3-codex", "codex", "sess-ledger-window-fix", 4*time.Hour + 50*time.Minute, 3, 0.31},
		{"run-eval-sweep", "eval-harness", "deepseek/deepseek-v4.1-flash:floor", "openrouter", "sess-eval-sweep-live", 4*time.Hour + 35*time.Minute, 5, 0.08},
		{"run-studio-migrate", "web-studio", "gemini-2.5-pro", "gemini", "sess-studio-chart-grid", 2*time.Hour + 20*time.Minute, 3, 0.19},
	}

	var workflows []local.WorkflowAgent
	var sdkObs []local.SDKObservation
	sdkIdx := 0

	for _, cr := range coordRuns {
		runStart := end.Add(-cr.startAgo)
		sessKey := local.SessionKey(cr.sess)
		rootFrame := "frame-" + cr.runKey + "-root"

		for lane := 0; lane < cr.lanes; lane++ {
			laneStart := runStart.Add(time.Duration(lane*4) * time.Minute)
			laneEnd := laneStart.Add(time.Duration(18+lane*3) * time.Minute)
			inTok := int64(24_000 + lane*6_500)
			outTok := int64(6_800 + lane*1_400)
			cacheTok := int64(135_000 + lane*22_000)
			totalTok := inTok + outTok + cacheTok
			cost := cr.laneCost * (1.0 + 0.15*float64(lane))

			workflows = append(workflows, local.WorkflowAgent{
				RunKey:      cr.runKey,
				AgentKey:    fmt.Sprintf("%s/lane-%d", cr.runKey, lane),
				Index:       lane,
				Repo:        cr.repo,
				Model:       cr.model,
				Provider:    cr.provider,
				Grain:       "workflow_agent",
				Status:      "completed",
				StartedAt:   laneStart,
				EndedAt:     laneEnd,
				SessionKey:  sessKey,
				Disposition: "included",
				Tokens: local.Tokens{
					Input:      tok(inTok),
					Output:     tok(outTok),
					CacheRead:  tok(cacheTok),
					CacheWrite: tok(4_200),
					Reasoning:  tok(1_200),
					Total:      tok(totalTok),
				},
				RecordedUSD: f64(cost),
			})

			sdkIdx++
			frameKey := rootFrame
			childAttempt := ""
			retryRel := "unknown"
			if lane > 0 {
				frameKey = fmt.Sprintf("frame-%s-child-%d", cr.runKey, lane)
				childAttempt = fmt.Sprintf("attempt-%d", lane)
				retryRel = "observed"
			}
			sdkObs = append(sdkObs, local.SDKObservation{
				Key:             fmt.Sprintf("sdk-%04d", sdkIdx),
				InvocationKey:   fmt.Sprintf("inv-%04d", sdkIdx),
				SessionKey:      sessKey,
				Repo:            cr.repo,
				Model:           cr.model,
				Provider:        cr.provider,
				RootRunKey:      rootFrame,
				FrameRunKey:     frameKey,
				ChildAttemptKey: childAttempt,
				Pairing:         "paired",
				Disposition:     "nonadditive_evidence",
				Grain:           "sdk_stream_invocation",
				Outcome:         "success",
				RetryRelation:   retryRel,
				Time:            laneStart.Add(2 * time.Minute),
				Tokens: local.Tokens{
					Input:     tok(inTok),
					Output:    tok(outTok),
					CacheRead: tok(cacheTok),
					Total:     tok(totalTok),
				},
			})
		}
	}

	firstObs := end.Add(-35 * 24 * time.Hour)
	lastObs := end.Add(-3 * time.Minute)
	coverage := []local.Coverage{
		{Status: "available", Agent: "claude", Root: "demo://claude", Stores: 1, Files: 42, Read: 42, Units: len(observations) / 3, First: &firstObs, Last: &lastObs},
		{Status: "available", Agent: "pi", Root: "demo://pi", Stores: 1, Files: 38, Read: 38, Units: len(observations) / 3, WorkflowUnits: len(workflows), SDKUnits: len(sdkObs), First: &firstObs, Last: &lastObs},
		{Status: "available", Agent: "codex", Root: "demo://codex", Stores: 1, Files: 24, Read: 24, Units: len(observations) / 5, First: &firstObs, Last: &lastObs},
		{Status: "available", Agent: "gemini", Root: "demo://gemini", Stores: 1, Files: 19, Read: 19, Units: len(observations) / 6, First: &firstObs, Last: &lastObs},
	}

	return local.Result{
		Observations:    observations,
		WorkflowAgents:  workflows,
		SDKObservations: sdkObs,
		Coverage:        coverage,
	}
}
