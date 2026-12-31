package derive

import (
	"fmt"
	"sort"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
	"github.com/mschulkind-oss/tokenbadger/internal/uistate"
)

// eventRank is the design's ordering across types; within a type rows are
// newest first, ties by larger multiple/drop.
var eventRank = map[string]int{
	EventCostAnomaly:           0,
	EventCacheDrop:             1,
	EventQueueStall:            2,
	EventQuotaOscillation:      3,
	EventNewProviderFirst:      4,
	EventMultiProvider:         5,
	EventTagCreated:            6,
	EventCompactionPrefixBreak: 7,
	EventPeakScheduleExposure:  8,
}

// briefEvents computes the closed taxonomy from the inputs named in the
// plan and nothing else.
func briefEvents(b BriefPayload, res local.Result, rows []local.Observation, in BriefInputs, f Filter, priorHitRatesKnown int) []BriefEvent {
	events := []BriefEvent{}
	windowKey := windowKeyOf(f)

	// cost_anomaly: the window total against the trailing median.
	if m := b.Totals.TrailingMedianCost; m != nil && b.Totals.BlendedCost.Blended != nil &&
		b.Totals.PriorsKnown >= MinPriors && *m > 0 &&
		*b.Totals.BlendedCost.Blended >= AnomalyMultiple**m {
		multiple := *b.Totals.BlendedCost.Blended / *m
		events = append(events, BriefEvent{
			Type: EventCostAnomaly, Key: windowKey,
			Time: formatInstant(f.AsOf), Source: SourceWindowRollup, Multiple: &multiple,
			Text: fmt.Sprintf("%s cost %s was %s× its trailing median (%s).",
				scopeLabel(f, in), fmtUSD(*b.Totals.BlendedCost.Blended), trimFloat(multiple),
				fmtUSD(*m)),
			Link: briefLink("projects", f, f.Since, f.AsOf, in.TagSlugs),
		})
	}

	// cache_drop: the window rate against the trailing median rate.
	if h, med := b.Totals.CacheHitRate.Pct, b.Totals.MedianPriorHitRate; h != nil && med != nil &&
		priorHitRatesKnown >= MinPriors {
		drop := *med - *h
		if drop > CacheDropPoints {
			events = append(events, BriefEvent{
				Type: EventCacheDrop, Key: windowKey,
				Time: formatInstant(f.AsOf), Source: SourceWindowRollup, DropPoints: &drop,
				Text: fmt.Sprintf("Cache hit rate %s%% is %s pts below trailing median.",
					trimFloat(*h), trimFloat(drop)),
				Link: briefLink("cache", f, f.Since, f.AsOf, in.TagSlugs),
			})
		}
	}

	// queue_stall: TTFT > QueueStallTTFTMS per named grain (never pooled).
	events = append(events, queueStallEvents(res, rows, f, in)...)

	// quota_oscillation: unreset/oscillation sentinel events in the window (S14).
	events = append(events, quotaOscillationEvents(in, f)...)

	// new_provider_first_seen: generations log only, day precision.
	events = append(events, firstSeenEvents(in, f)...)

	// multi_provider_session: observation provider evidence.
	events = append(events, multiProviderEvents(rows, f, in)...)

	// compaction_prefix_break: architectural prefix breaks above the PD cold-prefill floor.
	events = append(events, compactionPrefixBreakEvents(rows, f, in)...)

	// peak_schedule_exposure: windowed provider surcharge exposure.
	events = append(events, peakScheduleEvents(rows, f, in)...)

	// tag_created: a current tag created inside the window.
	for _, tag := range in.Tags {
		if tag.CreatedAt.IsZero() || !within(tag.CreatedAt, f) {
			continue
		}
		tagSlugs := make([]string, len(in.TagSlugs), len(in.TagSlugs)+1)
		copy(tagSlugs, in.TagSlugs)
		tagSlugs = append(tagSlugs, tag.Slug)
		events = append(events, BriefEvent{
			Type: EventTagCreated, Key: tag.Slug,
			Time: tag.CreatedAt.UTC().Format("2006-01-02"), DayPrecision: true,
			Source: SourceTagStore, Tag: tag.Slug,
			Text: fmt.Sprintf("Tag %s now covers %s.", tagLabel(tag), tagRange(tag)),
			Link: briefLink("projects", f, f.Since, f.AsOf, tagSlugs),
		})
	}

	sort.SliceStable(events, func(i, j int) bool {
		a, b := events[i], events[j]
		if eventRank[a.Type] != eventRank[b.Type] {
			return eventRank[a.Type] < eventRank[b.Type]
		}
		if a.Time != b.Time {
			return a.Time > b.Time
		}
		return magnitude(a) > magnitude(b)
	})
	return dedupeEvents(events)
}

func magnitude(e BriefEvent) float64 {
	switch {
	case e.Multiple != nil:
		return *e.Multiple
	case e.DropPoints != nil:
		return *e.DropPoints
	case e.TTFTMS != nil && QueueStallTTFTMS > 0:
		return *e.TTFTMS / QueueStallTTFTMS
	case e.ColdPrefillTokens != nil:
		return float64(*e.ColdPrefillTokens)
	case e.PeakSharePct != nil:
		return *e.PeakSharePct
	}
	return 0
}

// dedupeEvents keeps one row per (type,key): identical evidence re-emits an
// identical row.
func dedupeEvents(events []BriefEvent) []BriefEvent {
	seen := map[string]bool{}
	out := events[:0]
	for _, e := range events {
		k := e.Type + "|" + e.Key
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, e)
	}
	return out
}

func peakScheduleEvents(rows []local.Observation, f Filter, in BriefInputs) []BriefEvent {
	exposures := PeakScheduleExposuresFromObservations(rows)
	out := make([]BriefEvent, 0, len(exposures))
	for _, exp := range exposures {
		if !exp.Exposed || exp.PeakSharePct == nil {
			continue
		}
		when := exp.LatestPeakTime
		if when == "" {
			when = formatInstant(f.AsOf)
		}
		pct := *exp.PeakSharePct
		out = append(out, BriefEvent{
			Type:         EventPeakScheduleExposure,
			Key:          exp.Provider,
			Time:         when,
			Source:       SourceObservationsSchedule,
			Provider:     exp.Provider,
			PeakSharePct: &pct,
			Text: fmt.Sprintf("%s: %d of %d requests (%s%%) fell in %s.",
				exp.Provider, exp.PeakCount, exp.TotalTimestamps, trimFloat(pct), exp.Rule.Description),
			Link: briefLink("models", f, f.Since, f.AsOf, in.TagSlugs),
		})
	}
	return out
}

func firstSeenEvents(in BriefInputs, f Filter) []BriefEvent {
	rows := FirstSeenProviders(in.Generations, f)
	out := make([]BriefEvent, 0, len(rows))
	for _, row := range rows {
		// The key and the sentence are R2's; the list itself is the one
		// FirstSeenProviders spelling Cache reads too.
		out = append(out, BriefEvent{
			Type: EventNewProviderFirst, Key: row.Provider + "|" + row.Model,
			Time: row.Day, DayPrecision: true,
			Source: SourceGenerationsLogDay, Provider: row.Provider, Model: row.Model,
			Text: fmt.Sprintf("First generations from %s on %s (%s).", row.Provider, row.Model, row.Day),
			// PA-15's trigger fired: R3's #/models page owns the provider/model
			// story now, so the first-seen event links there.
			Link: briefLink("models", f, f.Since, f.AsOf, in.TagSlugs),
		})
	}
	return out
}

func multiProviderEvents(rows []local.Observation, f Filter, in BriefInputs) []BriefEvent {
	type session struct {
		providers map[string]struct{}
		earliest  time.Time
	}
	byKey := map[string]*session{}
	for _, o := range rows {
		if o.Session == "" || o.Provider == "" {
			continue
		}
		s := byKey[o.Session]
		if s == nil {
			s = &session{providers: map[string]struct{}{}, earliest: o.Time}
			byKey[o.Session] = s
		}
		if o.Time.Before(s.earliest) {
			s.earliest = o.Time
		}
		s.providers[o.Provider] = struct{}{}
	}
	keys := make([]string, 0, len(byKey))
	for k, s := range byKey {
		if len(s.providers) >= 2 {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	out := make([]BriefEvent, 0, len(keys))
	for _, raw := range keys {
		s := byKey[raw]
		// Dedup keeps one row per session key, so the sentence's N is the one
		// session this row reports; the provider count is not a session count.
		out = append(out, BriefEvent{
			Type: EventMultiProvider, Key: HashedSessionKey(raw),
			Time: formatInstant(s.earliest), Source: SourceObservationsProvider,
			SessionKey: HashedSessionKey(raw),
			Text:       "1 session touched >1 provider; cache candidates on Cache.",
			Link:       briefLink("cache", f, f.Since, f.AsOf, in.TagSlugs),
		})
	}
	return out
}

// eventOmissions names each taxonomy type this run could not compute.
func eventOmissions(rows []local.Observation, in BriefInputs) []BriefOmission {
	out := []BriefOmission{}
	if len(in.Generations) == 0 && in.GenerationsPath != "" {
		out = append(out, BriefOmission{Type: EventNewProviderFirst, Reason: OmitGenerationsUnavailable})
	}
	if in.TagStoreError != "" {
		out = append(out, BriefOmission{Type: EventTagCreated, Reason: OmitTagStoreUnreadable})
	}
	hasSession := false
	for _, o := range rows {
		if o.Session != "" {
			hasSession = true
			break
		}
	}
	if !hasSession {
		out = append(out,
			BriefOmission{Type: EventMultiProvider, Reason: OmitNoSessionKeys},
			BriefOmission{Type: EventCompactionPrefixBreak, Reason: OmitNoSessionKeys},
		)
	}
	return out
}

func compactionPrefixBreakEvents(rows []local.Observation, f Filter, in BriefInputs) []BriefEvent {
	breaks := detectCompactionPrefixBreaks(rows, f, in.TagSlugs)
	out := make([]BriefEvent, 0, len(breaks))
	for _, b := range breaks {
		coldTokens := b.ColdPrefillTokens
		text := fmt.Sprintf("Compaction prefix break: %dk cold prefill on %s (architectural prefix break, not provider invalidation).",
			coldTokens/1000, b.Model)
		if b.LatencyCostMS != nil && *b.LatencyCostMS > 0 {
			text = fmt.Sprintf("Compaction prefix break: %dk cold prefill (+%ss vs warm) on %s (architectural prefix break).",
				coldTokens/1000, trimFloat(*b.LatencyCostMS/1000), b.Model)
		}
		out = append(out, BriefEvent{
			Type:              EventCompactionPrefixBreak,
			Key:               b.SessionKey + "|" + b.Time,
			Time:              b.Time,
			Source:            SourceObservationsCompaction,
			Provider:          b.Provider,
			Model:             b.Model,
			SessionKey:        b.SessionKey,
			Classification:    b.Classification,
			ColdPrefillTokens: &coldTokens,
			LatencyCostMS:     b.LatencyCostMS,
			Text:              text,
			Link:              sessionDetailLink(b.SessionKey, f, in.TagSlugs),
		})
	}
	return out
}

func sessionDetailLink(sessionKey string, f Filter, tags []string) string {
	scope := uistate.Scope{
		Range:     uistate.RangeCustom,
		Since:     f.Since,
		AsOf:      f.AsOf,
		Projects:  f.Projects,
		Models:    f.Models,
		Providers: f.Providers,
		Tags:      tags,
	}
	return uistate.EncodeHash(uistate.Route{Page: "sessions", Key: sessionKey}, scope)
}

// briefLink builds the owning surface's page hash pinned to this window and
// scope through the one uistate serializer the UI uses, so a row's link
// cannot drift from the page's scope.
func briefLink(page string, f Filter, since, asOf time.Time, tags []string) string {
	scope := uistate.Scope{
		Range:     uistate.RangeCustom,
		Since:     since,
		AsOf:      asOf,
		Projects:  f.Projects,
		Models:    f.Models,
		Providers: f.Providers,
		Tags:      tags,
	}
	return uistate.EncodeHash(uistate.Route{Page: page}, scope)
}

func tagLabel(tag TagRef) string {
	if tag.Label != "" {
		return tag.Label
	}
	return tag.Slug
}

func tagRange(tag TagRef) string {
	end := "now"
	if tag.Until != nil {
		end = tag.Until.UTC().Format("2006-01-02")
	}
	return tag.Since.UTC().Format("2006-01-02") + " – " + end
}

// dayStart is the UTC calendar day a day-precision record belongs to.
func dayStart(t time.Time) time.Time {
	y, m, d := t.UTC().Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

func windowKeyOf(f Filter) string {
	return formatInstant(f.Since) + "/" + formatInstant(f.AsOf)
}

func within(t time.Time, f Filter) bool {
	if !f.Since.IsZero() && t.Before(f.Since) {
		return false
	}
	if !f.AsOf.IsZero() && t.After(f.AsOf) {
		return false
	}
	return true
}

func formatInstant(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func splitPair(label string) (string, string) {
	for i := 0; i < len(label); i++ {
		if label[i] == 0 {
			return label[:i], label[i+1:]
		}
	}
	return label, ""
}

func fmtUSD(v float64) string { return fmt.Sprintf("$%.2f", v) }

// trimFloat prints a ratio without trailing zeros, so a 2.0× reads "2".
func trimFloat(v float64) string {
	s := fmt.Sprintf("%.2f", v)
	for len(s) > 0 && s[len(s)-1] == '0' {
		s = s[:len(s)-1]
	}
	if len(s) > 0 && s[len(s)-1] == '.' {
		s = s[:len(s)-1]
	}
	return s
}

// scopeLabel names the population an event's sentence is about.
func scopeLabel(f Filter, in BriefInputs) string {
	if len(f.Projects) > 0 {
		return f.Projects[0]
	}
	if len(in.TagSlugs) > 0 {
		for _, tag := range in.Tags {
			if tag.Slug == in.TagSlugs[0] {
				return tagLabel(tag)
			}
		}
		return in.TagSlugs[0]
	}
	return "Window"
}

type stallGroup struct {
	grain      string
	provider   string
	model      string
	maxTTFT    float64
	decodeMS   *float64
	latest     time.Time
	count      int
	sessionKey string
}

// queueStallEvents emits one queue_stall event per (grain, provider, model)
// that exceeds QueueStallTTFTMS, keeping each timing grain strictly separate.
func queueStallEvents(res local.Result, rows []local.Observation, f Filter, in BriefInputs) []BriefEvent {
	groups := map[string]*stallGroup{}
	record := func(grain, provider, model string, t time.Time, ttft float64, decode *float64, rawSession string) {
		if ttft <= QueueStallTTFTMS {
			return
		}
		k := grain + "\x00" + provider + "\x00" + model
		g := groups[k]
		if g == nil {
			g = &stallGroup{grain: grain, provider: provider, model: model}
			groups[k] = g
		}
		g.count++
		if t.After(g.latest) {
			g.latest = t
		}
		if ttft >= g.maxTTFT {
			g.maxTTFT = ttft
			g.decodeMS = decode
			if rawSession != "" {
				g.sessionKey = HashedSessionKey(rawSession)
			}
		}
	}

	for _, o := range rows {
		ttft, decode := obsTTFTAndDecode(o)
		if ttft == nil {
			continue
		}
		record(o.Grain, o.Provider, o.Model, o.Time, *ttft, decode, o.Session)
	}
	for _, x := range res.SDKObservations {
		if !sdkMatchesFilter(x, f) || x.Disposition == "excluded_conflict" || x.Pairing == "conflict" {
			continue
		}
		if x.FirstContentMS == nil || *x.FirstContentMS < 0 {
			continue
		}
		var decode *float64
		if x.CompletedMS != nil && *x.CompletedMS >= *x.FirstContentMS {
			d := *x.CompletedMS - *x.FirstContentMS
			decode = &d
		}
		grain := x.Grain
		if grain == "" {
			grain = "sdk"
		}
		record(grain, x.Provider, x.Model, x.Time, *x.FirstContentMS, decode, x.RunKey)
	}

	if len(groups) == 0 {
		return nil
	}
	keys := make([]string, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	out := make([]BriefEvent, 0, len(keys))
	for _, k := range keys {
		g := groups[k]
		ttft := g.maxTTFT
		prov := g.provider
		if prov == "" {
			prov = "unknown"
		}
		mod := g.model
		if mod == "" {
			mod = "unknown"
		}
		out = append(out, BriefEvent{
			Type:       EventQueueStall,
			Key:        g.grain + "|" + g.provider + "|" + g.model,
			Time:       formatInstant(g.latest),
			Source:     SourceTimingObservations,
			TTFTMS:     &ttft,
			DecodeMS:   g.decodeMS,
			StallCount: g.count,
			Grain:      g.grain,
			Provider:   g.provider,
			Model:      g.model,
			SessionKey: g.sessionKey,
			Text: fmt.Sprintf("%s (%s, grain=%s) queue stall: TTFT %ss (>%ss) across %d request(s).",
				prov, mod, g.grain, trimFloat(ttft/1000.0), trimFloat(QueueStallTTFTMS/1000.0), g.count),
			Link: briefLink("cache", f, f.Since, f.AsOf, in.TagSlugs),
		})
	}
	return out
}

func obsTTFTAndDecode(o local.Observation) (ttftMS *float64, decodeMS *float64) {
	var completed *float64
	switch o.Grain {
	case "tokstats":
		if o.TokStats == nil || o.TokStats.FirstDeltaInvalid {
			return nil, nil
		}
		if o.TokStats.FirstDeltaMS != nil && *o.TokStats.FirstDeltaMS >= 0 {
			v := *o.TokStats.FirstDeltaMS
			ttftMS = &v
		}
		if o.TokStats.E2EMS != nil && *o.TokStats.E2EMS > 0 {
			v := float64(*o.TokStats.E2EMS)
			completed = &v
		} else if o.TokStats.DurationMS != nil && *o.TokStats.DurationMS > 0 {
			v := float64(*o.TokStats.DurationMS)
			completed = &v
		}
	case "legacy_tokrate":
		if o.Performance == nil {
			return nil, nil
		}
		if o.Performance.TTFTMS != nil && *o.Performance.TTFTMS >= 0 {
			v := *o.Performance.TTFTMS
			ttftMS = &v
		}
		if o.Performance.TurnMS != nil && *o.Performance.TurnMS > 0 {
			v := *o.Performance.TurnMS
			completed = &v
		} else if o.Performance.AnchoredBy == "turn_start" && o.Performance.TurnStartedAt != nil && o.Performance.EndedAt != nil && *o.Performance.EndedAt > *o.Performance.TurnStartedAt {
			v := float64(*o.Performance.EndedAt - *o.Performance.TurnStartedAt)
			completed = &v
		}
	default:
		return nil, nil
	}
	if ttftMS != nil && completed != nil && *completed >= *ttftMS {
		d := *completed - *ttftMS
		decodeMS = &d
	}
	return ttftMS, decodeMS
}

func sdkMatchesFilter(x local.SDKObservation, f Filter) bool {
	if !f.Since.IsZero() && x.Time.Before(f.Since) {
		return false
	}
	if !f.AsOf.IsZero() && x.Time.After(f.AsOf) {
		return false
	}
	if !f.TagSince.IsZero() && x.Time.Before(f.TagSince) {
		return false
	}
	if !f.TagUntil.IsZero() && x.Time.After(f.TagUntil) {
		return false
	}
	if len(f.Projects) > 0 && !contains(f.Projects, x.Repo) {
		return false
	}
	if len(f.Models) > 0 && !contains(f.Models, x.Model) {
		return false
	}
	if len(f.Providers) > 0 && !contains(f.Providers, x.Provider) {
		return false
	}
	if f.Agent != "" && f.Agent != "pi" {
		return false
	}
	if f.Role != "" && f.Role != "unassigned" {
		return false
	}
	if f.ModelType != "" && pricing.ClassifyModelType(x.Model) != f.ModelType {
		return false
	}
	return true
}

// quotaOscillationEvents emits one quota_oscillation alert per (plan, window)
// when unreset/oscillation sentinel events occur inside the requested window.
func quotaOscillationEvents(in BriefInputs, f Filter) []BriefEvent {
	if len(in.QuotaSentinels) == 0 {
		return nil
	}
	type oscGroup struct {
		plan      string
		window    string
		count     int
		latest    QuotaSentinelRef
		hasLatest bool
	}
	groups := map[string]*oscGroup{}
	for _, s := range in.QuotaSentinels {
		if s.DetectedAt.IsZero() || !within(s.DetectedAt, f) {
			continue
		}
		if !f.TagSince.IsZero() && s.DetectedAt.Before(f.TagSince) {
			continue
		}
		if !f.TagUntil.IsZero() && s.DetectedAt.After(f.TagUntil) {
			continue
		}
		k := s.Plan + "\x00" + s.Window
		g := groups[k]
		if g == nil {
			g = &oscGroup{plan: s.Plan, window: s.Window}
			groups[k] = g
		}
		g.count++
		if !g.hasLatest || s.DetectedAt.After(g.latest.DetectedAt) {
			g.latest = s
			g.hasLatest = true
		}
	}
	if len(groups) == 0 {
		return nil
	}
	keys := make([]string, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	out := make([]BriefEvent, 0, len(keys))
	for _, k := range keys {
		g := groups[k]
		s := g.latest
		planLabel := g.plan
		if planLabel == "" {
			planLabel = "quota"
		}
		if g.window != "" {
			planLabel = planLabel + " (" + g.window + ")"
		}
		text := fmt.Sprintf("Quota oscillation on %s: %.0f%% -> %.0f%% -> %.0f%% (held %.0fs, blocked phantom reset).",
			planLabel, s.PrePercent, s.TransientPercent, s.RecoveredPercent, s.HysteresisSecs)
		if g.count > 1 {
			text = fmt.Sprintf("Quota oscillation on %s (%d events): latest %.0f%% -> %.0f%% -> %.0f%% (held %.0fs, blocked phantom reset).",
				planLabel, g.count, s.PrePercent, s.TransientPercent, s.RecoveredPercent, s.HysteresisSecs)
		}
		out = append(out, BriefEvent{
			Type:   EventQuotaOscillation,
			Key:    g.plan + "|" + g.window,
			Time:   formatInstant(s.DetectedAt),
			Source: SourceQuotaSentinels,
			Plan:   g.plan,
			Window: g.window,
			Text:   text,
			Link:   briefLink("brief", f, f.Since, f.AsOf, in.TagSlugs),
		})
	}
	return out
}
