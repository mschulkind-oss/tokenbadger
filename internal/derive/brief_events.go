package derive

import (
	"fmt"
	"sort"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/uistate"
)

// eventRank is the design's ordering across types; within a type rows are
// newest first, ties by larger multiple/drop.
var eventRank = map[string]int{
	EventCostAnomaly:      0,
	EventCacheDrop:        1,
	EventNewProviderFirst: 2,
	EventMultiProvider:    3,
	EventTagCreated:       4,
}

// briefEvents computes the closed taxonomy from the inputs named in the
// plan and nothing else.
func briefEvents(b BriefPayload, rows []local.Observation, in BriefInputs, f Filter) []BriefEvent {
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
	if h, med := b.Totals.CacheHitRate.Pct, b.Totals.MedianPriorHitRate; h != nil && med != nil {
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

	// new_provider_first_seen: generations log only, day precision.
	events = append(events, firstSeenEvents(in, f)...)

	// multi_provider_session: observation provider evidence.
	events = append(events, multiProviderEvents(rows, f, in)...)

	// tag_created: a current tag created inside the window.
	for _, tag := range in.Tags {
		if tag.CreatedAt.IsZero() || !within(tag.CreatedAt, f) {
			continue
		}
		events = append(events, BriefEvent{
			Type: EventTagCreated, Key: tag.Slug,
			Time: tag.CreatedAt.UTC().Format("2006-01-02"), DayPrecision: true,
			Source: SourceTagStore, Tag: tag.Slug,
			Text: fmt.Sprintf("Tag %s now covers %s.", tagLabel(tag), tagRange(tag)),
			Link: briefLink("projects", f, f.Since, f.AsOf, append(in.TagSlugs, tag.Slug)),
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
		out = append(out, BriefOmission{Type: EventMultiProvider, Reason: OmitNoSessionKeys})
	}
	return out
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
