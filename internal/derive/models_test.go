package derive

// R3 Models derivation cases. The fixture rows are built here because
// localfixture's rows carry no session key (R2 M5); every expectation is
// either a literal value computed by hand from these rows or a relation the
// plan names (share sums, the consequence identity).

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/localfixture"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
)

func modelsTime(t *testing.T, ts string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339, ts)
	if err != nil {
		t.Fatalf("bad fixture time %q: %v", ts, err)
	}
	return v.UTC()
}

// modelRow builds one additive row with all three token fields known.
func modelRow(t *testing.T, ts, repo, model, provider, session string, in, out, cache int64) local.Observation {
	t.Helper()
	return local.Observation{
		IdentityKey: "id-" + ts + session + model,
		Disposition: "included",
		Repo:        repo,
		Model:       model,
		Provider:    provider,
		Time:        modelsTime(t, ts),
		Session:     session,
		Tokens: local.Tokens{
			Input: local.Token{Value: i64(in)}, Output: local.Token{Value: i64(out)},
			CacheRead: local.Token{Value: i64(cache)},
		},
	}
}

// modelsFixture is the mix/rate fixture: one hour-bucket window, two families,
// two sessions, both families marketplace-priced by the default card.
//
//	row 1 00:10 alpha deepseek-v4.1-flash openrouter s1 in10 out5 cache5
//	row 2 01:10 alpha deepseek-v4.1-flash openrouter s1 in10 out5 cache5
//	row 3 00:20 beta  deepseek-floor      streamlake s2 in30 out10 cache10
func modelsFixture(t *testing.T) (local.Result, Filter, pricing.Card, []pricing.Subscription) {
	t.Helper()
	card, err := pricing.ResolveCard("streamlake-floor@2026-10-21")
	if err != nil {
		t.Fatalf("card: %v", err)
	}
	res := local.Result{Observations: []local.Observation{
		modelRow(t, "2026-10-10T00:10:00Z", "alpha", "deepseek-v4.1-flash", "openrouter", "s1", 10, 5, 5),
		modelRow(t, "2026-10-10T01:10:00Z", "alpha", "deepseek-v4.1-flash", "openrouter", "s1", 10, 5, 5),
		modelRow(t, "2026-10-10T00:20:00Z", "beta", "deepseek-floor", "streamlake", "s2", 30, 10, 10),
	}}
	f := Filter{Since: modelsTime(t, "2026-10-10T00:00:00Z"), AsOf: modelsTime(t, "2026-10-10T04:00:00Z")}
	return res, f, card, []pricing.Subscription{localfixture.Subscription()}
}

// TestModelsMixSharesSumTo100 pins catalog 3's three shares: each is the
// family's own division over the named denominator (literals from the fixture
// rows) and the three series sum to 100 in every bucket.
func TestModelsMixSharesSumTo100(t *testing.T) {
	res, f, card, subs := modelsFixture(t)
	mix := ModelMix(res, f, &card, subs)
	if mix.BucketWidth != "hour" || len(mix.Buckets) != 2 {
		t.Fatalf("bucket_width=%q buckets=%d, want hour/2", mix.BucketWidth, len(mix.Buckets))
	}
	// Tokens: A = 20+20 = 40, B = 50, total 90.
	// Cost:  row = in*0.150/1e6 + out*0.600/1e6 + cache*0.003/1e6
	//        row1 = 1.5e-6 + 3e-6 + 0.015e-6 = 4.515e-6 (x2 for A) = 9.03e-6
	//        row3 = 4.5e-6 + 6e-6 + 0.03e-6  = 10.53e-6
	fam := map[string]MixFamily{}
	for _, row := range mix.Families {
		fam[row.Family] = row
	}
	a, b := fam["deepseek-v4.1-flash"], fam["deepseek-floor"]
	near(t, a.TokenSharePct, 40.0/90.0*100, "A token_share_pct")
	near(t, b.TokenSharePct, 50.0/90.0*100, "B token_share_pct")
	near(t, a.CostSharePct, 9.03/19.56*100, "A cost_share_pct")
	near(t, b.CostSharePct, 10.53/19.56*100, "B cost_share_pct")
	near(t, a.SessionSharePct, 50, "A session_share_pct")
	near(t, b.SessionSharePct, 50, "B session_share_pct")
	if *a.TokenSharePct+*b.TokenSharePct < 99.999999 {
		t.Fatalf("token shares do not sum to 100: %v + %v", *a.TokenSharePct, *b.TokenSharePct)
	}

	// Each share column sums to 100 across the series in a bucket that holds
	// every family (a family absent from a bucket has a null share, never 0).
	for bucket := 0; bucket < 1; bucket++ {
		for column, pick := range map[string]func(MixPoint) *float64{
			"token":   func(p MixPoint) *float64 { return p.TokenSharePct },
			"cost":    func(p MixPoint) *float64 { return p.CostSharePct },
			"session": func(p MixPoint) *float64 { return p.SessionSharePct },
		} {
			var sum float64
			for _, series := range mix.Series {
				v := pick(series.Points[bucket])
				if v == nil {
					t.Fatalf("series %s bucket %d has a null %s share", series.Family, bucket, column)
				}
				sum += *v
			}
			if math.Abs(sum-100) > 1e-9 {
				t.Fatalf("%s shares sum to %v in bucket %d, want 100", column, sum, bucket)
			}
		}
	}
	// Bucket 00 holds both families: 70 tokens, sessions s1+s2 = 2.
	if got := *mix.Buckets[0].Tokens; got != 70 {
		t.Fatalf("bucket 0 tokens = %d, want 70", got)
	}
	if mix.Buckets[0].Sessions != 2 {
		t.Fatalf("bucket 0 sessions = %d, want 2", mix.Buckets[0].Sessions)
	}
}

// TestModelsMixBucketingRule pins PA-5: hour under 48h, day at 48h, UTC
// truncation and the last bucket clipped at as_of.
func TestModelsMixBucketingRule(t *testing.T) {
	res, _, card, subs := modelsFixture(t)
	base := modelsTime(t, "2026-10-10T00:00:00Z")

	hour := Filter{Since: base, AsOf: base.Add(47*time.Hour + 59*time.Minute)}
	if got := ModelMix(res, hour, &card, subs).BucketWidth; got != "hour" {
		t.Fatalf("47h59m bucket_width = %q, want hour", got)
	}
	day := Filter{Since: base, AsOf: base.Add(48 * time.Hour)}
	mix := ModelMix(res, day, &card, subs)
	if mix.BucketWidth != "day" {
		t.Fatalf("48h bucket_width = %q, want day", mix.BucketWidth)
	}
	if len(mix.Buckets) != 1 || mix.Buckets[0].Start != "2026-10-10T00:00:00Z" {
		t.Fatalf("day buckets = %+v, want one at UTC midnight", mix.Buckets)
	}
	if mix.Buckets[0].End != "2026-10-11T00:00:00Z" {
		t.Fatalf("day bucket end = %q, want start+24h", mix.Buckets[0].End)
	}
	// The last bucket is clipped at as_of, not at start+width.
	clipped := Filter{Since: base, AsOf: base.Add(90 * time.Minute)}
	cm := ModelMix(res, clipped, &card, subs)
	if len(cm.Buckets) != 2 || cm.Buckets[1].End != "2026-10-10T01:30:00Z" {
		t.Fatalf("clipped buckets = %+v, want last end at as_of", cm.Buckets)
	}
	// The sparkline uses the same buckets: one value per bucket.
	// deepseek-v4.1-flash is metered/marketplace with non-nil Blended cost, so CostPerOutput returns positive values.
	cpo := CostPerOutput(res, clipped, &card, subs, "deepseek-v4.1-flash")
	if len(cpo) != 2 {
		t.Fatalf("sparkline points = %d, want 2 (one per bucket)", len(cpo))
	}
	for i, v := range cpo {
		if v == nil || *v <= 0 {
			t.Fatalf("cpo[%d] = %v, want positive blended cost per output for metered model", i, v)
		}
	}
	// A subscription model has non-nil Shadow cost, so CostPerOutput returns positive values.
	subRes := local.Result{Observations: []local.Observation{
		modelRow(t, "2026-10-10T00:10:00Z", "alpha", "gpt-5.1-codex", "codex", "s1", 100, 50, 0),
	}}
	subCPO := CostPerOutput(subRes, clipped, &card, subs, "gpt-5.1-codex")
	if len(subCPO) != 1 || subCPO[0] == nil || *subCPO[0] <= 0 {
		t.Fatalf("subscription CostPerOutput = %+v, want positive value", subCPO)
	}
}

// TestModelsMixTopNAndOther pins the PD fold: ShareTopN named series then one
// Other carrying the remainder, with no family lost from the ledger.
func TestModelsMixTopNAndOther(t *testing.T) {
	res, f, card, subs := modelsFixture(t)
	for i := 0; i < ShareTopN+2; i++ {
		res.Observations = append(res.Observations, modelRow(t,
			"2026-10-10T02:00:00Z", "gamma", "extra-"+string(rune('a'+i)), "openrouter", "s3", 10, 5, 5))
	}
	mix := ModelMix(res, f, &card, subs)
	if len(mix.Series) != ShareTopN+1 {
		t.Fatalf("series = %d, want %d named + Other", len(mix.Series), ShareTopN)
	}
	last := mix.Series[len(mix.Series)-1]
	if !last.Other || last.Family != "Other" {
		t.Fatalf("last series = %+v, want Other", last)
	}
	if len(mix.Families) != 12 {
		t.Fatalf("ledger families = %d, want all 12 listed (2 fixture + 10 added)", len(mix.Families))
	}
}

// TestModelsMixUnknownTokensNullShare: a bucket with an unavailable token
// field nulls that bucket's token shares and counts the rows.
func TestModelsMixUnknownTokensNullShare(t *testing.T) {
	res, f, card, subs := modelsFixture(t)
	unknown := modelRow(t, "2026-10-10T00:30:00Z", "alpha", "deepseek-v4.1-flash", "openrouter", "s4", 0, 0, 0)
	unknown.Tokens.Input = local.Token{}
	res.Observations = append(res.Observations, unknown)
	mix := ModelMix(res, f, &card, subs)
	if mix.TokenUnknownRows != 1 {
		t.Fatalf("token_unknown_rows = %d, want 1", mix.TokenUnknownRows)
	}
	if mix.Buckets[0].Tokens != nil || mix.Buckets[0].TokenUnknownRows != 1 {
		t.Fatalf("bucket 0 = %+v, want a null token total and one counted row", mix.Buckets[0])
	}
	for _, series := range mix.Series {
		if p := series.Points[0].TokenSharePct; p != nil {
			t.Fatalf("series %s bucket 0 token share = %v, want null", series.Family, *p)
		}
	}
}

// TestEffectiveRateCacheAdjusted pins catalog 4: the numerator is the same
// repricer's blended dollar and the denominator includes cache_read.
func TestEffectiveRateCacheAdjusted(t *testing.T) {
	res, f, card, subs := modelsFixture(t)
	row := EffectiveRate(res, f, &card, subs, "deepseek-v4.1-flash")
	// 9.03e-6 over 40 tokens (10+5+5 twice) = 0.22575 $/Mtok.
	near(t, row.PerMtok, 9.03e-6/40*1e6, "per_mtok")
	if row.Tokens == nil || *row.Tokens != 40 {
		t.Fatalf("tokens = %v, want 40 (input+output+cache_read)", row.Tokens)
	}
	near(t, row.Blended, 9.03e-6, "blended")
	if row.NullReason != "" {
		t.Fatalf("null_reason = %q, want empty", row.NullReason)
	}
}

// TestEffectiveRateUnknownNull: an unknown rate and an unavailable token
// total each null the rate with a reason, never 0.
func TestEffectiveRateUnknownNull(t *testing.T) {
	_, f, card, subs := modelsFixture(t)
	mystery := local.Result{Observations: []local.Observation{
		modelRow(t, "2026-10-10T00:10:00Z", "alpha", "mystery-model", "", "s1", 10, 5, 5),
	}}
	row := EffectiveRate(mystery, f, &card, subs, "mystery-model")
	if row.PerMtok != nil {
		t.Fatalf("per_mtok = %v, want null", *row.PerMtok)
	}
	if row.NullReason == "" {
		t.Fatal("null_reason is empty; an unknown rate must name its reason")
	}

	partial := modelRow(t, "2026-10-10T00:10:00Z", "alpha", "deepseek-v4.1-flash", "openrouter", "s1", 10, 5, 5)
	partial.Tokens.CacheRead = local.Token{}
	res := local.Result{Observations: []local.Observation{partial}}
	row = EffectiveRate(res, f, &card, subs, "deepseek-v4.1-flash")
	if row.PerMtok != nil || row.NullReason != NullTokensUnknown {
		t.Fatalf("per_mtok=%v reason=%q, want null/tokens_unknown", row.PerMtok, row.NullReason)
	}
}

// TestWasteRankingFloor pins the PD 1k floor and the ordering rule.
func TestWasteRankingFloor(t *testing.T) {
	res, f, card, subs := modelsFixture(t)
	res.Observations = append(res.Observations,
		modelRow(t, "2026-10-10T02:00:00Z", "alpha", "gpt-5.1-codex", "codex", "below", 10, MinOutputTokens-1, 0),
		modelRow(t, "2026-10-10T02:10:00Z", "alpha", "gpt-5.1-codex", "codex", "atfloor", 10, MinOutputTokens, 0),
		modelRow(t, "2026-10-10T02:20:00Z", "beta", "gpt-5.1-codex", "codex", "high", 10, MinOutputTokens*4, 0),
	)
	waste := WasteRanking(res, f, &card, subs, WasteSenseShadow)
	if waste.FloorTokens != MinOutputTokens {
		t.Fatalf("floor_tokens = %d, want %d", waste.FloorTokens, MinOutputTokens)
	}
	// The fixture's own two sessions (5 and 10 output tokens) are below the
	// floor too, so three sessions are excluded and counted.
	if waste.BelowFloor != 3 {
		t.Fatalf("below_floor = %d, want 3", waste.BelowFloor)
	}
	if len(waste.Rows) != 2 {
		t.Fatalf("rows = %d, want the two at-or-above-floor sessions", len(waste.Rows))
	}
	// Shadow is fee/capacity per token, so the 4x-output session has the
	// lower cost per output: high (4k out) sorts below atfloor (1k out).
	if waste.Rows[0].Key != HashedSessionKey("atfloor") || waste.Rows[1].Key != HashedSessionKey("high") {
		t.Fatalf("order = %s,%s, want atfloor,high (cost/output desc)",
			waste.Rows[0].Key, waste.Rows[1].Key)
	}
	near(t, waste.Rows[0].CostPerOutput, *waste.Rows[0].Cost/float64(*waste.Rows[0].OutputTokens), "cost_per_output")
}

// TestWasteRankingSense: one ranking never mixes senses.
func TestWasteRankingSense(t *testing.T) {
	res, f, card, subs := modelsFixture(t)
	res.Observations = append(res.Observations,
		modelRow(t, "2026-10-10T02:00:00Z", "alpha", "deepseek-v4.1-flash", "openrouter", "metered", 10, MinOutputTokens*2, 0),
		modelRow(t, "2026-10-10T02:10:00Z", "alpha", "gpt-5.1-codex", "codex", "subscription", 10, MinOutputTokens*2, 0),
	)
	shadow := WasteRanking(res, f, &card, subs, WasteSenseShadow)
	actual := WasteRanking(res, f, &card, subs, WasteSenseActual)
	if len(shadow.Rows) != 1 || shadow.Rows[0].Key != HashedSessionKey("subscription") {
		t.Fatalf("shadow rows = %+v, want the subscription session only", shadow.Rows)
	}
	if len(actual.Rows) != 1 || actual.Rows[0].Key != HashedSessionKey("metered") {
		t.Fatalf("actual rows = %+v, want the metered session only", actual.Rows)
	}
	if shadow.Rows[0].Sense != WasteSenseShadow || actual.Rows[0].Sense != WasteSenseActual {
		t.Fatal("a row's sense label does not match its ranking")
	}
	// The default sense is shadow (PA-7).
	if WasteRanking(res, f, &card, subs, "").Sense != WasteSenseShadow {
		t.Fatal("default sense is not shadow")
	}
}

// TestWasteRankingNoSessionKey: keyless rows are counted and excluded, and
// only hashed keys are emitted.
func TestWasteRankingNoSessionKey(t *testing.T) {
	res, f, card, subs := modelsFixture(t)
	keyless := modelRow(t, "2026-10-10T02:00:00Z", "alpha", "gpt-5.1-codex", "codex", "", 10, MinOutputTokens*2, 0)
	res.Observations = append(res.Observations, keyless)
	waste := WasteRanking(res, f, &card, subs, WasteSenseShadow)
	if waste.RowsWithoutSession != 1 {
		t.Fatalf("rows_without_session = %d, want 1", waste.RowsWithoutSession)
	}
	for _, row := range waste.Rows {
		if strings.Contains(row.Key, "s1") || len(row.Key) != 24 {
			t.Fatalf("row key %q is not a 24-char hash", row.Key)
		}
	}
}

// providerFixture is catalog 9's input: three generations across two providers
// in one day, plus one token-unavailable record.
func providerFixture(t *testing.T) []GenerationDay {
	day := modelsTime(t, "2026-10-10T00:00:00Z")
	return []GenerationDay{
		{Provider: "streamlake", Model: "deepseek-v4.1-flash", Day: day, Tokens: i64(100)},
		{Provider: "streamlake", Model: "deepseek-v4.1-flash", Day: day, Tokens: i64(100)},
		{Provider: "together", Model: "deepseek-v4.1-flash", Day: day, Tokens: i64(200)},
	}
}

// TestProviderChoiceShareAndConsequence pins catalog 9: shares sum to 100 and
// the consequence is the same payload's rate times the provider's tokens.
func TestProviderChoiceShareAndConsequence(t *testing.T) {
	res, f, card, subs := modelsFixture(t)
	providers := ProviderChoice(res, f, &card, subs, ProviderChoiceInput{Generations: providerFixture(t), Upstream: true})
	if providers.Precision != "day" {
		t.Fatalf("precision = %q, want day", providers.Precision)
	}
	if !strings.Contains(providers.Caveat, "day-precision") || !strings.Contains(providers.Caveat, "lower bound") {
		t.Fatalf("caveat = %q, want the day-precision lower-bound wording", providers.Caveat)
	}
	var genSum float64
	for _, row := range providers.Rows {
		genSum += *row.GenerationSharePct
		if row.CostConsequence != nil {
			near(t, row.CostConsequence, *row.Effective.PerMtok*float64(*row.Tokens)/1e6, "cost_consequence")
		}
	}
	if math.Abs(genSum-100) > 1e-9 {
		t.Fatalf("generation shares sum to %v, want 100", genSum)
	}
	if providers.Rows[0].Provider != "streamlake" || providers.Rows[0].Generations != 2 {
		t.Fatalf("first row = %+v, want streamlake with 2 generations", providers.Rows[0])
	}
	// The fixture's observations carry an openrouter and a streamlake row, so
	// the streamlake provider's rate is known and its consequence is priced.
	if providers.Rows[0].CostConsequence == nil {
		t.Fatal("streamlake cost_consequence is null, want a priced consequence")
	}
}

// TestProviderChoiceAdherenceNA pins the n/a rule: never 100% at zero floor
// requests.
func TestProviderChoiceAdherenceNA(t *testing.T) {
	res, f, card, subs := modelsFixture(t)
	none := ProviderChoice(res, f, &card, subs, ProviderChoiceInput{
		Generations: providerFixture(t), Upstream: true,
		Adherence: []ProviderAdherence{{Provider: "streamlake", FloorRequests: 0, Adherent: 0}},
	})
	if none.AdherenceRate != nil || none.AdherenceText != "n/a" {
		t.Fatalf("adherence = %v/%q, want null/n-a", none.AdherenceRate, none.AdherenceText)
	}
	one := ProviderChoice(res, f, &card, subs, ProviderChoiceInput{
		Generations: providerFixture(t), Upstream: true,
		Adherence: []ProviderAdherence{{Provider: "streamlake", FloorRequests: 1, Adherent: 0}},
	})
	if one.AdherenceRate == nil || *one.AdherenceRate >= 1 {
		t.Fatalf("adherence = %v, want a rate below 1", one.AdherenceRate)
	}
	if !strings.Contains(one.AdherenceText, "1 floor request") {
		t.Fatalf("adherence_text = %q, want the floor count printed", one.AdherenceText)
	}
}

// TestProviderChoiceTagBandsNeverBlend: two tags yield two bands, and a
// tag-scoped payload excludes the out-of-tag rows.
func TestProviderChoiceTagBandsNeverBlend(t *testing.T) {
	res, f, card, subs := modelsFixture(t)
	until := modelsTime(t, "2026-10-11T00:00:00Z")
	tags := []TagRef{
		{Slug: "a", Label: "A", Since: modelsTime(t, "2026-10-10T00:00:00Z"), Until: &until},
		{Slug: "b", Label: "B", Since: modelsTime(t, "2026-10-10T02:00:00Z")},
	}
	payload := ProviderChoice(res, f, &card, subs, ProviderChoiceInput{Generations: providerFixture(t), Upstream: true, Tags: tags})
	if len(payload.Bands) != 2 {
		t.Fatalf("bands = %d, want 2", len(payload.Bands))
	}
	// A tag window that starts after the generations excludes every one.
	tagged := f
	tagged.TagSince = modelsTime(t, "2026-10-20T00:00:00Z")
	payload = ProviderChoice(res, tagged, &card, subs, ProviderChoiceInput{Generations: providerFixture(t), Upstream: true, Tags: tags})
	if payload.Generations != 0 || len(payload.Rows) != 0 {
		t.Fatalf("tag-scoped generations = %d rows=%d, want none in the tag range", payload.Generations, len(payload.Rows))
	}
}

// readinessFixture is one gated pair with the shipped counts the slot reads.
func readinessFixture(t *testing.T) (ReadinessInputs, []ReadinessCohort) {
	t.Helper()
	cohorts := []ReadinessCohort{
		{Family: "deepseek-v4.1-flash", N: 12, ThinkingKnown: true, ThinkingUniform: true},
		{Family: "deepseek-floor", N: 9, ThinkingKnown: true, ThinkingUniform: true},
	}
	in := ReadinessInputs{
		Compared: cohorts,
		Shipped: ShippedReadiness{
			Thinking:    ReadinessCounts{Known: 21},
			Upstream:    "known",
			Denominator: 21,
			Cohorts: []ReadinessCohort{
				{Family: "deepseek-v4.1-flash", RequestedMatch: true},
				{Family: "deepseek-floor", RequestedMatch: true},
			},
		},
		Since: modelsTime(t, "2026-10-10T00:00:00Z"),
		AsOf:  modelsTime(t, "2026-10-11T00:00:00Z"),
	}
	return in, cohorts
}

// TestReadinessSlotNamesMissingField pins the five conditions in order.
func TestReadinessSlotNamesMissingField(t *testing.T) {
	in, _ := readinessFixture(t)
	if got := ComparisonReadiness(in); !got.Claimable || len(got.Gaps) != 0 {
		t.Fatalf("fully-known matched pair = %+v, want claimable with no gap", got)
	}

	unknown := in
	unknown.Shipped.Thinking = ReadinessCounts{Known: 3, Unknown: 4}
	unknown.Shipped.Gaps = []ReadinessGap{{Field: "requested_thinking", Affected: 4, Denominator: 7, Action: "recollect ancestry"}}
	got := ComparisonReadiness(unknown)
	if got.Claimable || got.Field != ReadinessUnknownThinking || got.N != 4 {
		t.Fatalf("unknown thinking = %+v, want unknown_thinking with n=4", got)
	}
	if !strings.Contains(got.Text, ReadinessUnknownThinking) || !strings.Contains(got.Text, "n=4") {
		t.Fatalf("text = %q, want the field name and n=", got.Text)
	}
	if got.Action != "recollect ancestry" {
		t.Fatalf("action = %q, want the shipped gap's action", got.Action)
	}

	// A pair that fails two conditions names the earlier one.
	both := unknown
	both.Compared = []ReadinessCohort{{Family: "deepseek-v4.1-flash", N: 1}, {Family: "deepseek-floor", N: 1}}
	if got := ComparisonReadiness(both); got.Field != ReadinessUnknownThinking {
		t.Fatalf("field = %q, want unknown_thinking to win over insufficient_n", got.Field)
	}

	matched := in
	matched.Shipped.Cohorts = []ReadinessCohort{{Family: "deepseek-v4.1-flash", RequestedMatch: false}, {Family: "deepseek-floor", RequestedMatch: true}}
	if got := ComparisonReadiness(matched); got.Field != ReadinessUnmatchedCohorts {
		t.Fatalf("field = %q, want unmatched_cohorts", got.Field)
	}

	small := in
	small.Compared = []ReadinessCohort{{Family: "deepseek-v4.1-flash", N: MinMedianN - 1}, {Family: "deepseek-floor", N: 9}}
	if got := ComparisonReadiness(small); got.Field != ReadinessInsufficientN || got.N != MinMedianN-1 {
		t.Fatalf("small pair = %+v, want insufficient_n with n=%d", got, MinMedianN-1)
	}

	upstream := in
	upstream.Shipped.Upstream = "unavailable"
	upstream.Shipped.Gaps = []ReadinessGap{{Field: "upstream_attribution", Affected: 21, Denominator: 21, Action: "obtain analytics"}}
	if got := ComparisonReadiness(upstream); got.Field != ReadinessMissingUpstream || got.N != 21 {
		t.Fatalf("upstream = %+v, want missing_upstream_attribution with the shipped n", got)
	}

	rate := in
	rate.CostUnknown = []string{"mystery-model"}
	if got := ComparisonReadiness(rate); got.Field != ReadinessUnknownRate || !strings.Contains(got.Text, "mystery-model") {
		t.Fatalf("unknown rate = %+v, want unknown_rate naming the model", got)
	}

	none := in
	none.Compared = nil
	if got := ComparisonReadiness(none); got.Field != ReadinessNotComputed || got.Claimable {
		t.Fatalf("no pair = %+v, want not_computed", got)
	}
}

// TestReadinessMapsShippedCounts: the slot's n is the shipped Affected
// verbatim (a deliberately odd value shows up unchanged) and the unmatched
// leg reads the shipped RequestedMatch with every count known.
func TestReadinessMapsShippedCounts(t *testing.T) {
	in, _ := readinessFixture(t)
	in.Shipped.Thinking = ReadinessCounts{Known: 3, Unknown: 2}
	in.Shipped.Gaps = []ReadinessGap{{Field: "requested_thinking", Affected: 7, Denominator: 9, Action: "producer must snapshot thinking"}}
	got := ComparisonReadiness(in)
	if got.N != 7 {
		t.Fatalf("n = %d, want the shipped Affected 7 verbatim", got.N)
	}
	if got.Action != "producer must snapshot thinking" {
		t.Fatalf("action = %q, want the shipped action", got.Action)
	}
	if len(got.Gaps) != 1 || got.Gaps[0].Affected != 7 || got.Gaps[0].Denominator != 9 {
		t.Fatalf("gaps = %+v, want the shipped gap copied", got.Gaps)
	}
	if !strings.Contains(got.Compare, "tokenbadger compare") || !strings.Contains(got.Compare, "--grain all") {
		t.Fatalf("compare = %q, want the compare command with its real flags", got.Compare)
	}

	unmatched := in
	unmatched.Shipped.Thinking = ReadinessCounts{Known: 21}
	unmatched.Shipped.Cohorts = []ReadinessCohort{{Family: "deepseek-v4.1-flash", RequestedMatch: false}}
	if got := ComparisonReadiness(unmatched); got.Field != ReadinessUnmatchedCohorts {
		t.Fatalf("field = %q, want unmatched_cohorts from the shipped flag alone", got.Field)
	}
}

// TestAdditiveRowsOnePredicate: the one evidence predicate drops
// ambiguous-identity and non-matching rows, and PriceRollup prices exactly
// the rows it keeps.
func TestAdditiveRowsOnePredicate(t *testing.T) {
	res, f, card, subs := modelsFixture(t)
	ambiguous := modelRow(t, "2026-10-10T00:30:00Z", "alpha", "deepseek-v4.1-flash", "openrouter", "s9", 100, 100, 100)
	ambiguous.Disposition = "ambiguous_identity"
	res.Observations = append(res.Observations, ambiguous)
	outside := modelRow(t, "2026-10-09T00:30:00Z", "alpha", "deepseek-v4.1-flash", "openrouter", "s8", 100, 100, 100)
	res.Observations = append(res.Observations, outside)

	rows := additiveRows(res, f)
	if len(rows) != 3 {
		t.Fatalf("additive rows = %d, want the 3 in-window non-ambiguous rows", len(rows))
	}
	var hand float64
	for _, o := range rows {
		hand += *pricing.Price(MixOf(o), &card, subs).Blended
	}
	roll := PriceRollup(res, f, &card, subs)
	if math.Abs(*roll.Blended-hand) > 1e-15 {
		t.Fatalf("PriceRollup = %v, hand sum = %v", *roll.Blended, hand)
	}
}

// TestModelsAssemblerOneGrain: every ledger speed cell names the one resolved
// grain and no cell carries a second one.
func TestModelsAssemblerOneGrain(t *testing.T) {
	res, f, card, subs := modelsFixture(t)
	speed := ModelSpeedPayload{Grain: "sdk", Caveat: "client completion boundary",
		Rows: []ModelSpeedRow{{Family: "deepseek-floor", Grain: "sdk", N: 9, P50: f64(20)}}}
	payload := Models(res, f, &card, subs, ModelsInputs{Speed: speed, Sources: map[string]PanelSource{"mix": {CLI: "c", Endpoint: "e"}}})
	if payload.BucketWidth != "hour" || payload.Empty {
		t.Fatalf("payload = %+v, want an hour-bucketed non-empty window", payload)
	}
	if payload.KnownCost == 0 || payload.WindowCost.Blended == nil {
		t.Fatal("assembler lost the window's known cost")
	}
	for _, row := range payload.Ledger {
		if row.Speed.Grain != "sdk" {
			t.Fatalf("row %s speed grain = %q, want the one resolved grain", row.Family, row.Speed.Grain)
		}
	}
	if payload.Sources["mix"].CLI != "c" {
		t.Fatal("assembler dropped the panel sources")
	}
	// The readiness slot gates the pair from the ledger's own rates.
	if payload.Readiness.Claimable {
		t.Fatalf("readiness = %+v, want a gated pair (no shipped cohorts in this input)", payload.Readiness)
	}
}

func TestModelsCounterfactualAndPeakScheduleExposure(t *testing.T) {
	c := card(t)
	since := time.Date(2026, 10, 5, 0, 0, 0, 0, time.UTC) // Monday
	asOf := time.Date(2026, 10, 6, 0, 0, 0, 0, time.UTC)
	f := Filter{Since: since, AsOf: asOf}

	res := local.Result{Observations: []local.Observation{
		// Mon 02:00Z falls inside DeepSeek UTC weekday peak (01:00-04:00Z).
		row("2026-10-05T02:00:00Z", "alpha", "s1", "deepseek", marketModel, 1_000_000, 500_000, 9_000_000),
		// Mon 14:00Z is off-peak on DeepSeek, flat 24/7 on deepinfra.
		row("2026-10-05T14:00:00Z", "alpha", "s2", "deepinfra", marketModel, 1_000_000, 500_000, 9_000_000),
	}}

	parity := 0.98
	missingCacheCard := pricing.CandidateCard{
		Version:       "missing-cache@2026-10-21",
		Route:         "openrouter:unknown",
		InputPerM:     f64(0.15),
		OutputPerM:    f64(0.60),
		CacheReadPerM: nil,
	}
	kiloCard, err := pricing.ResolveCard("kilo@2026-10-21")
	if err != nil {
		t.Fatal(err)
	}

	payload := Models(res, f, &c, nil, ModelsInputs{
		Upstream: true,
		Generations: []GenerationDay{
			{Provider: "deepseek", Model: marketModel, Day: since},
			{Provider: "deepinfra", Model: marketModel, Day: since},
		},
		CandidateCards:     []pricing.CandidateCard{kiloCard.ToCandidateCard(), missingCacheCard},
		ParityCacheHitRate: &parity,
	})

	if payload.Counterfactuals.ParityCacheHitRate == nil || *payload.Counterfactuals.ParityCacheHitRate != parity {
		t.Fatalf("ParityCacheHitRate = %v, want %v", payload.Counterfactuals.ParityCacheHitRate, parity)
	}
	if len(payload.Counterfactuals.Candidates) != 2 {
		t.Fatalf("expected 2 candidate results, got %d", len(payload.Counterfactuals.Candidates))
	}
	if payload.Counterfactuals.Candidates[0].NullReason != "" || payload.Counterfactuals.Candidates[0].BlendedPerMUSD == nil {
		t.Fatalf("expected priced kilo candidate, got %+v", payload.Counterfactuals.Candidates[0])
	}
	if payload.Counterfactuals.Candidates[1].NullReason != pricing.ReasonRateUnknown || payload.Counterfactuals.Candidates[1].BlendedPerMUSD != nil {
		t.Fatalf("expected rate_unknown with nil cost on missing cache card, got %+v", payload.Counterfactuals.Candidates[1])
	}

	if len(payload.PeakScheduleExposures) != 2 {
		t.Fatalf("expected 2 peak schedule exposures, got %d", len(payload.PeakScheduleExposures))
	}
	// Sorted by provider: deepinfra, deepseek
	if payload.PeakScheduleExposures[0].Provider != "deepinfra" || payload.PeakScheduleExposures[0].Exposed {
		t.Fatalf("deepinfra should not be exposed: %+v", payload.PeakScheduleExposures[0])
	}
	if payload.PeakScheduleExposures[1].Provider != "deepseek" || !payload.PeakScheduleExposures[1].Exposed || payload.PeakScheduleExposures[1].PeakCount != 1 {
		t.Fatalf("deepseek should be exposed with PeakCount=1: %+v", payload.PeakScheduleExposures[1])
	}
	// ProviderChoice rows also carry PeakSchedule.
	for _, pr := range payload.Providers.Rows {
		if pr.PeakSchedule == nil {
			t.Fatalf("provider row %s missing PeakSchedule", pr.Provider)
		}
		if pr.Provider == "deepseek" && !pr.PeakSchedule.Exposed {
			t.Fatalf("provider row deepseek should be exposed: %+v", pr.PeakSchedule)
		}
	}
}

func f64(v float64) *float64 { return &v }

func TestModelsEndpointHealthPassthrough(t *testing.T) {
	card := streamlakeCard(t)
	f := briefWindowBounds()
	res := local.Result{Observations: []local.Observation{
		row("2026-10-11T17:00:00Z", "alpha", "s1", marketRoute, marketModel, 1000, 100, 0),
	}}
	health := EndpointHealthPayload{
		Grain: "tokstats",
		Rows: []EndpointHealthRow{{
			ModelFamily:     "deepseek-floor",
			Provider:        "deepinfra",
			Grain:           "tokstats",
			N:               10,
			QueueStallCount: 2,
			TTFTP50MS:       f64(125_000),
			BaselineTokS:    f64(120),
			DeepContextTokS: f64(30),
			DecodeRatio:     f64(0.25),
			DecodeDegraded:  true,
		}},
	}
	payload := Models(res, f, &card, nil, ModelsInputs{EndpointHealth: health})
	if payload.EndpointHealth.Grain != "tokstats" || len(payload.EndpointHealth.Rows) != 1 {
		t.Fatalf("endpoint_health = %+v", payload.EndpointHealth)
	}
	if !payload.EndpointHealth.Rows[0].DecodeDegraded || payload.EndpointHealth.Rows[0].QueueStallCount != 2 {
		t.Fatalf("endpoint_health row = %+v", payload.EndpointHealth.Rows[0])
	}

	emptyPayload := Models(res, f, &card, nil, ModelsInputs{})
	if emptyPayload.EndpointHealth.Rows == nil {
		t.Fatal("endpoint_health.Rows should be non-nil empty slice")
	}
}

func TestCounterfactualsFromObservationsNilBaseCard(t *testing.T) {
	obs := []local.Observation{
		modelRow(t, "2026-10-10T00:10:00Z", "alpha", "deepseek-v4.1-flash", "openrouter", "s1", 1000, 200, 5000),
	}
	suite := CounterfactualsFromObservations(obs, nil, nil, nil)
	if suite.NullReason != pricing.ReasonRateUnknown {
		t.Fatalf("NullReason = %q, want %q", suite.NullReason, pricing.ReasonRateUnknown)
	}
	if suite.BaselineCard != "" {
		t.Fatalf("BaselineCard = %q, want empty", suite.BaselineCard)
	}
	if len(suite.Candidates) == 0 {
		t.Fatal("expected non-empty Candidates")
	}
	for _, c := range suite.Candidates {
		if c.VsBaselinePct != nil || c.SavingsUSD != nil {
			t.Fatalf("candidate should have nil baseline comparisons when baseCard is nil, got %+v", c)
		}
	}
}

func TestCostPerOutput_MeteredModelUsesBlended(t *testing.T) {
	c := streamlakeCard(t)
	o := modelRow(t, "2026-10-10T01:00:00Z", "alpha", "m1", "openrouter", "s1", 1_000_000, 100_000, 0)
	o.Grain = "tokstats"
	res := local.Result{Observations: []local.Observation{o}}
	f := Filter{
		Since: briefAt("2026-10-10T00:00:00Z"),
		AsOf:  briefAt("2026-10-10T02:00:00Z"),
	}
	pts := CostPerOutput(res, f, &c, nil, pricing.ModelFamily("m1"))
	if len(pts) != 1 || pts[0] == nil || *pts[0] <= 0 {
		t.Fatalf("expected non-nil positive CostPerOutput for metered model, got %+v", pts)
	}
}

func TestMixedGrainRefusal_AcrossDerivedAggregations(t *testing.T) {
	c := streamlakeCard(t)
	t0 := briefAt("2026-10-10T01:00:00Z")
	o1 := modelRow(t, "2026-10-10T01:00:00Z", "alpha", "m1", "openrouter", "s1", 1000, 2000, 500)
	o1.Grain = "tokstats"
	o2 := modelRow(t, "2026-10-10T01:05:00Z", "alpha", "m1", "openrouter", "s1", 1000, 2000, 500)
	o2.Grain = "legacy_tokrate"
	res := local.Result{Observations: []local.Observation{o1, o2}}
	f := Filter{
		Since: briefAt("2026-10-10T00:00:00Z"),
		AsOf:  briefAt("2026-10-10T02:00:00Z"),
	}

	// Projects
	proj := Projects(res, f, &c, nil)
	if len(proj.Rows) != 1 || proj.Rows[0].BlendedCost != nil || proj.Rows[0].TokensIn != nil || proj.Rows[0].DominantModel != nil {
		t.Fatalf("Projects should refuse mixed-grain pooling (including DominantModel), got %+v", proj.Rows)
	}

	// ModelMix (families and series points)
	mix := ModelMix(res, f, &c, nil)
	if len(mix.Families) != 1 || mix.Families[0].Cost != nil || mix.Families[0].Tokens != nil {
		t.Fatalf("ModelMix should refuse mixed-grain pooling, got %+v", mix.Families)
	}
	if len(mix.Series) != 1 || len(mix.Series[0].Points) == 0 {
		t.Fatalf("ModelMix should emit series points, got %+v", mix.Series)
	}
	for _, pt := range mix.Series[0].Points {
		if pt.Cost != nil || pt.Tokens != nil {
			t.Fatalf("ModelMix.Series point should refuse mixed-grain pooling, got %+v", pt)
		}
	}

	// ModelMix "Other" fold combining two families on distinct grains
	var otherObs []local.Observation
	for i := 0; i < ShareTopN+2; i++ {
		// Give the top ShareTopN higher tokens so the last two land in Other on distinct grains.
		tok := int64(10_000)
		grain := "tokstats"
		if i == ShareTopN {
			tok = 100
			grain = "tokstats"
		} else if i == ShareTopN+1 {
			tok = 100
			grain = "legacy_tokrate"
		}
		o := modelRow(t, "2026-10-10T01:00:00Z", "alpha", "m-"+string(rune('a'+i)), "openrouter", "s1", tok, tok, tok)
		o.Grain = grain
		otherObs = append(otherObs, o)
	}
	otherMix := ModelMix(local.Result{Observations: otherObs}, f, &c, nil)
	sawOther := false
	for _, s := range otherMix.Series {
		if !s.Other {
			continue
		}
		sawOther = true
		for _, pt := range s.Points {
			if pt.Cost != nil || pt.Tokens != nil {
				t.Fatalf("ModelMix.Series Other fold should refuse mixed-grain pooling, got %+v", pt)
			}
		}
	}
	if !sawOther {
		t.Fatalf("expected Other series in ModelMix, got %+v", otherMix.Series)
	}

	// SessionList (Sessions)
	sl := Sessions(res, f, time.Time{}, &c, nil)
	if len(sl.Rows) != 1 || sl.Rows[0].Cost.Blended != nil || sl.Rows[0].Cost.NullReason != "mixed_grains_not_pooled" || sl.Rows[0].Tokens != nil {
		t.Fatalf("Sessions should refuse mixed-grain pooling, got %+v", sl.Rows)
	}

	// EffectiveRate
	eff := EffectiveRate(res, f, &c, nil, pricing.ModelFamily("m1"))
	if eff.Blended != nil || eff.NullReason != "mixed_grains_not_pooled" {
		t.Fatalf("EffectiveRate should refuse mixed-grain pooling, got %+v", eff)
	}

	// CacheRate
	cr := CacheRate(res, f)
	if cr.Pct != nil || cr.NullReason != "mixed_grains_not_pooled" {
		t.Fatalf("CacheRate should refuse mixed-grain pooling, got %+v", cr)
	}

	// SessionDetail
	sd, err := SessionDetail(res, f, SessionKey("s1"), "", &c, nil)
	if err != nil {
		t.Fatalf("SessionDetail: %v", err)
	}
	if sd.Header.Cost.Blended != nil || sd.Header.Cost.NullReason != "mixed_grains_not_pooled" || sd.Header.Tokens.Input != nil {
		t.Fatalf("SessionDetail should refuse mixed-grain pooling, got %+v", sd.Header)
	}

	// BuildRunSummary tokens
	rs, err := BuildRunSummary(res, RunSummaryOptions{Since: f.Since, AsOf: f.AsOf, GeneratedAt: t0, PPIShapeMode: "none"})
	if err != nil {
		t.Fatalf("BuildRunSummary: %v", err)
	}
	if rs.Tokens.Total != nil || rs.NullReasons["tokens.total"] != "mixed_grains_not_pooled" {
		t.Fatalf("BuildRunSummary should refuse mixed-grain token pooling, got %+v (%v)", rs.Tokens, rs.NullReasons)
	}
}
