package activitycli

import (
	"fmt"
	"io"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/price"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/wire"
)

const tableTime = "2006-01-02 15:04:05"

func newTable(w io.Writer) *tabwriter.Writer { return tabwriter.NewWriter(w, 0, 4, 2, ' ', 0) }

func row(t *tabwriter.Writer, cells ...string) { fmt.Fprintln(t, strings.Join(cells, "\t")) }

func n(v int64) string { return strconv.FormatInt(v, 10) }

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func strPtr(s *string) string {
	if s == nil {
		return "-"
	}
	return orDash(*s)
}

func timeCell(t *wire.Instant, loc *time.Location) string {
	if t == nil {
		return "-"
	}
	return time.Time(*t).In(loc).Format(tableTime)
}

func instantCell(t wire.Instant, loc *time.Location) string { return timeCell(&t, loc) }

// costCell prints the cost, or the known part and the unpriced count when it is null.
func costCell(cost *string, known string, unpriced int64) string {
	if cost != nil {
		return *cost
	}
	return fmt.Sprintf("%s+ (%d unpriced)", known, unpriced)
}

func segmentCost(g wire.Segment) string {
	if g.CostUSD != nil {
		return *g.CostUSD
	}
	return g.KnownCostUSD + "+ (unpriced)"
}

func usageCost(u wire.Usage) string { return costCell(u.CostUSD, u.KnownCostUSD, u.Unpriced) }

func cacheWrite(t wire.Tokens) int64 { return t.CacheWrite5m + t.CacheWrite1h + t.CacheWriteUnsplit }

func allTokens(t wire.Tokens) int64 { return t.Input + t.Output + t.CacheRead + cacheWrite(t) }

// subCell shows subscription responses and their tokens; "-" when there are none. When some went to a provider
// that bills per token at published rates (GitHub Copilot), their cost at its rates follows, never in COST.
func subCell(subs ...wire.Subscription) string {
	var responses, tokens, pico, priced, unpriced int64
	for _, s := range subs {
		responses += s.Responses
		tokens += allTokens(s.Tokens)
		pico += decimalPico(s.KnownCostUSD)
		priced += s.Priced
		unpriced += s.Unpriced
	}
	if responses == 0 {
		return "-"
	}
	cell := fmt.Sprintf("%d resp %d tok", responses, tokens)
	if priced+unpriced == 0 {
		return cell
	}
	known := price.FormatUSD(pico)
	cost := &known
	if unpriced > 0 {
		cost = nil
	}
	return cell + " cost " + costCell(cost, known, unpriced)
}

func decimalPico(s string) int64 {
	r, ok := new(big.Rat).SetString(s)
	if !ok {
		return 0
	}
	r.Mul(r, big.NewRat(1_000_000_000_000, 1))
	return new(big.Int).Quo(r.Num(), r.Denom()).Int64()
}

// sumCost adds usages; the total is shown as unpriced when any part is.
func sumCost(us ...wire.Usage) string {
	var pico, unpriced int64
	for _, u := range us {
		pico += decimalPico(u.KnownCostUSD)
		unpriced += u.Unpriced
	}
	known := price.FormatUSD(pico)
	if unpriced > 0 {
		return costCell(nil, known, unpriced)
	}
	return known
}

func models(m []string) string { return orDash(strings.Join(m, ",")) }

func flagCounts(m map[string]int64) string {
	keys := make([]string, 0, len(m))
	for k, v := range m {
		if v > 0 {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for i, k := range keys {
		keys[i] = k + "=" + n(m[k])
	}
	return orDash(strings.Join(keys, ","))
}

func footer(w io.Writer, c wire.Coverage) error {
	statement := c.Statement
	if statement == "" {
		statement = wire.CoverageStatement
	}
	_, err := fmt.Fprintf(w, "%s\nlist-price estimate of metered responses; SUBSCRIPTION responses are counted in tokens, and a GitHub Copilot response's cost there is at Copilot's published rates, never in COST\n", statement)
	return err
}

func kv(w io.Writer, rows [][2]string) {
	t := newTable(w)
	for _, r := range rows {
		row(t, r[0], r[1])
	}
	t.Flush()
}

func optStr(s *string) string { return strPtr(s) }

func renderStatus(w io.Writer, s wire.Status, loc *time.Location) error {
	phase, watch := optStr(s.Collector.Phase), optStr(s.Collector.Watch)
	collector := "absent"
	if s.Collector.Present {
		collector = "present"
	} else if s.Collector.Reason != nil {
		collector = "absent (" + *s.Collector.Reason + ")"
	}
	kv(w, [][2]string{
		{"generation", n(s.Generation)},
		{"collector", collector},
		{"phase", phase},
		{"watch", watch},
		{"files behind", n(s.Files.Behind)},
		{"files current", n(s.Files.Current)},
		{"files error", n(s.Files.Error)},
		{"files gone", n(s.Files.Gone)},
		{"bytes behind", n(s.BytesBehind)},
		{"last commit", timeCell(s.LastCommitAt, loc)},
		{"catalog", s.Catalog.Revision},
		{"reprice remaining", n(s.Catalog.RepriceRemaining)},
		{"skips", fmt.Sprintf("synthetic %d  apiError %d  malformed %d  oversize %d  incomplete %d  otherRecord %d", s.Skips.Synthetic,
			s.Skips.APIError, s.Skips.Malformed, s.Skips.Oversize, s.Skips.Incomplete, s.Skips.Other)},
		{"cross-run duplicates", n(s.CrossRunDuplicates)},
		{"requests", fmt.Sprintf("recorded %d  twinned %d  background %d  unlinkedWorker %d  unmatched %d (ambiguous %d)  idConflict %d  tokenMismatch %d  channelMismatch %d",
			s.Requests.Recorded, s.Requests.Twinned, s.Requests.Background, s.Requests.UnlinkedWorker, s.Requests.Unmatched,
			s.Requests.Ambiguous, s.Requests.IDConflict, s.Requests.TokenMismatch, s.Requests.ChannelMismatch)},
		{"dirs capped", n(s.DirsCapped)},
		{"responses subscription (not metered)", n(s.Coverage.Responses.Subscription)},
		{"responses model inferred from session", n(s.Coverage.Responses.ModelInferred)},
	})
	return footer(w, s.Coverage)
}

func renderVerify(w io.Writer, v ledger.Verify) error {
	if v.OK && len(v.Differences) == 0 {
		_, err := fmt.Fprintf(w, "ok generation %d minute rows %d run rows %d\n", v.Generation, v.MinuteRows, v.RunRows)
		return err
	}
	t := newTable(w)
	row(t, "TABLE", "KEY", "COLUMN", "STORED", "RECOMPUTED")
	cell := func(p *int64) string {
		if p == nil {
			return "missing"
		}
		return n(*p)
	}
	for _, d := range v.Differences {
		row(t, d.Table, d.Key, d.Column, cell(d.Stored), cell(d.Recomputed))
	}
	t.Flush()
	return footer(w, wire.Coverage{})
}

func renderCoordinators(w io.Writer, c wire.Coordinators, loc *time.Location) error {
	t := newTable(w)
	row(t, "SESSION", "HARNESS", "WORKSPACE", "FIRST", "LAST", "WORKERS", "COORD_COST", "WORKER_COST", "TOTAL_COST", "COORD_SUBSCRIPTION", "WORKER_SUBSCRIPTION", "COORD_MODELS", "WORKER_MODELS", "FLAGS")
	for _, s := range c.Sessions {
		row(t, s.SessionID, s.Harness, orDash(s.Workspace), timeCell(s.FirstResponseAt, loc), timeCell(s.LastResponseAt, loc),
			n(s.WorkerCount), usageCost(s.Coordinator.Usage), usageCost(s.Workers.Usage), sumCost(s.Coordinator.Usage, s.Workers.Usage),
			subCell(s.Coordinator.Subscription), subCell(s.Workers.Subscription),
			models(s.Coordinator.Models), models(s.Workers.Models), flagCounts(s.Flags))
	}
	t.Flush()
	if c.Truncated {
		fmt.Fprintln(w, "truncated: more than 1000 sessions")
	}
	return footer(w, c.Coverage)
}

func renderRange(w io.Writer, r wire.Range, loc *time.Location) {
	fmt.Fprintln(w, "RANGE")
	kv(w, [][2]string{{"from", timeCell(r.From, loc)}, {"to", timeCell(r.To, loc)}, {"source", orDash(r.Source)}})
}

func renderBatchSessions(w io.Writer, b batchSessions, loc *time.Location) error {
	for i, s := range b.Sessions {
		if i > 0 {
			fmt.Fprintln(w)
		}
		if err := renderSession(w, s, loc); err != nil {
			return err
		}
	}
	if len(b.Errors) > 0 {
		if len(b.Sessions) > 0 {
			fmt.Fprintln(w)
		}
		fmt.Fprintln(w, "ERRORS")
		t := newTable(w)
		row(t, "SESSION", "STATUS", "CODE")
		for _, e := range b.Errors {
			row(t, e.SessionID, fmt.Sprintf("%d", e.Status), e.Code)
		}
		t.Flush()
	}
	return nil
}

func renderSession(w io.Writer, s wire.Session, loc *time.Location) error {
	fmt.Fprintf(w, "session %s  harness %s  workspace %s\n\n", s.SessionID, s.Harness, orDash(s.Workspace))
	renderRange(w, s.Range, loc)

	fmt.Fprintln(w, "\nSEGMENTS")
	t := newTable(w)
	row(t, "MODEL", "START", "END", "RESPONSES", "COST", "SUBSCRIPTION_RESPONSES")
	for _, g := range s.Segments {
		row(t, g.Model, instantCell(g.Start, loc), instantCell(g.End, loc), n(g.Responses), segmentCost(g), n(g.Subscription))
	}
	t.Flush()

	fmt.Fprintln(w, "\nRUNS")
	t = newTable(w)
	row(t, "ROLE", "AGENT", "TYPE", "SCOPE", "LINK", "REQUESTED", "RESOLVED", "OBSERVED", "FIRST", "LAST", "INPUT", "OUTPUT", "CACHE_READ", "CACHE_WRITE", "COST", "SUBSCRIPTION", "NONTERM", "FLAGS")
	for _, r := range s.Runs {
		agent := "-"
		if r.AgentID != nil {
			agent = *r.AgentID
		} else if r.Role == "worker" {
			agent = orDash(r.SessionID)
		}
		u := r.InRange
		row(t, r.Role, agent, strPtr(r.AgentType), r.Scope, strPtr(r.LinkEvidence), strPtr(r.RequestedAlias), strPtr(r.ResolvedModel), models(r.ObservedModels),
			timeCell(r.FirstResponseAt, loc), timeCell(r.LastResponseAt, loc), n(u.Tokens.Input), n(u.Tokens.Output), n(u.Tokens.CacheRead), n(cacheWrite(u.Tokens)),
			usageCost(u), subCell(u.Subscription), n(u.NonTerminal+u.Subscription.NonTerminal), orDash(strings.Join(r.Flags, ",")))
	}
	t.Flush()

	fmt.Fprintln(w, "\nTOTALS")
	t = newTable(w)
	row(t, "SIDE", "RESPONSES", "INPUT", "OUTPUT", "CACHE_READ", "CACHE_WRITE", "COST", "SUBSCRIPTION")
	for _, side := range []struct {
		name string
		u    wire.Usage
	}{{"coordinator", s.Totals.Coordinator}, {"new workers", s.Totals.NewWorkers}, {"continuing workers", s.Totals.ContinuingWorkers}, {"sum", s.Totals.Sum}} {
		u := side.u
		row(t, side.name, n(u.Responses), n(u.Tokens.Input), n(u.Tokens.Output), n(u.Tokens.CacheRead), n(cacheWrite(u.Tokens)), usageCost(u), subCell(u.Subscription))
	}
	t.Flush()

	fmt.Fprintln(w, "\nLAUNCHES WITHOUT USAGE")
	t = newTable(w)
	row(t, "AT", "REQUESTED", "TYPE")
	for _, l := range s.LaunchesNoUsage {
		row(t, timeCell(l.At, loc), strPtr(l.RequestedAlias), strPtr(l.AgentType))
	}
	t.Flush()

	if s.Scenario != nil {
		sc := s.Scenario
		fmt.Fprintln(w, "\nSCENARIO")
		fmt.Fprintln(w, sc.Label)
		kv(w, [][2]string{
			{"model", sc.Model},
			{"priced at", instantCell(sc.At, loc)},
			{"cost", costCell(sc.CostUSD, sc.KnownCostUSD, sc.Unpriced)},
			{"unpriced reasons", reasons(sc.UnpricedReasons)},
			{"subscription excluded", n(sc.Excluded)},
		})
	}

	fmt.Fprintln(w, "\nCONCURRENT UNLINKED")
	t = newTable(w)
	row(t, "SESSION", "HARNESS", "FIRST", "LAST", "RESPONSES", "COST", "SUBSCRIPTION")
	for _, u := range s.ConcurrentUnlinked {
		row(t, u.SessionID, u.Harness, timeCell(u.FirstResponseAt, loc), timeCell(u.LastResponseAt, loc), n(u.InRange.Responses), usageCost(u.InRange),
			subCell(u.InRange.Subscription))
	}
	t.Flush()
	if u := s.UnlinkedWorkerCalls; u.Responses > 0 {
		fmt.Fprintf(w, "\nunlinked worker calls (records only, in no total): %s responses, %s\n", n(u.Responses), usageCost(u))
	}

	fmt.Fprintln(w, "\nCOVERAGE")
	coverageBlock(w, s.Coverage, loc)
	return footer(w, s.Coverage)
}

func reasons(m map[string]int64) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for i, k := range keys {
		keys[i] = k + "=" + n(m[k])
	}
	return orDash(strings.Join(keys, ","))
}

func coverageBlock(w io.Writer, c wire.Coverage, loc *time.Location) {
	r := c.Responses
	kv(w, [][2]string{
		{"workspaces", orDash(strings.Join(c.Workspaces, ","))},
		{"files behind", n(c.FilesBehind)},
		{"bytes behind", n(c.BytesBehind)},
		{"files error", n(c.FilesError)},
		{"files gone", n(c.FilesGone)},
		{"oldest unread modified", timeCell(c.OldestUnreadModifiedAt, loc)},
		{"responses non-terminal", n(r.NonTerminal)},
		{"responses undated", n(r.Undated)},
		{"responses unknown counter", n(r.UnknownCounter)},
		{"responses unpriced", n(r.Unpriced)},
		{"responses route assumed", n(r.RouteAssumed)},
		{"responses duration inferred", n(r.DurationInferred)},
		{"responses provider unknown", n(r.ProviderUnknown)},
		{"responses subscription (not metered)", n(r.Subscription)},
		{"responses model inferred from session", n(r.ModelInferred)},
		{"unpriced reasons", reasons(c.UnpricedReasons)},
	})
}

func renderSeries(w io.Writer, s wire.Series, _ *time.Location) error {
	loc := time.UTC
	if s.Timezone != "" {
		if l, err := time.LoadLocation(s.Timezone); err == nil {
			loc = l
		}
	}
	t := newTable(w)
	row(t, "BUCKET_START", "GROUP", "RESPONSES", "INPUT", "OUTPUT", "CACHE_READ", "CACHE_WRITE", "COST", "SUBSCRIPTION")
	for i, b := range s.Buckets {
		for _, g := range s.Groups {
			if i >= len(g.Values) {
				continue
			}
			u := g.Values[i]
			row(t, instantCell(b.Start, loc), g.Key, n(u.Responses), n(u.Tokens.Input), n(u.Tokens.Output), n(u.Tokens.CacheRead), n(cacheWrite(u.Tokens)), usageCost(u), subCell(u.Subscription))
		}
	}
	t.Flush()
	return footer(w, s.Coverage)
}

func renderCoverage(w io.Writer, c wire.CoverageAnswer, loc *time.Location) error {
	if len(c.ByWorkspace) == 0 {
		coverageBlock(w, c.Coverage, loc)
		return footer(w, c.Coverage)
	}
	for i, ws := range c.ByWorkspace {
		if i > 0 {
			fmt.Fprintln(w)
		}
		fmt.Fprintf(w, "workspace %s\n", orDash(ws.Workspace))
		coverageBlock(w, ws.Coverage, loc)
	}
	return footer(w, c.Coverage)
}

func renderCapabilities(w io.Writer, c wire.Capabilities) error {
	s := c.Series
	t := newTable(w)
	row(t, "version", c.Version)
	row(t, "layouts", strings.Join(s.Layouts, " "))
	row(t, "buckets", strings.Join(s.Buckets, " "))
	row(t, "dimensions", strings.Join(s.Dimensions, " ")+" (or "+s.GroupNone+")")
	row(t, "filters", strings.Join(s.Filters, " "))
	row(t, "limits", fmt.Sprintf("%d buckets, %d values, %d group dimensions", s.Limits.Buckets, s.Limits.Values, s.Limits.GroupDimensions))
	t.Flush()
	t = newTable(w)
	row(t, "COLUMN", "UNIT", "CHANNEL", "ESTIMATE", "COMPLETENESS")
	for _, name := range wire.ColumnNames {
		m := s.Columns[name]
		row(t, name, m.Unit, m.Channel, fmt.Sprint(m.Estimate), orDash(m.CompletenessColumn))
	}
	return t.Flush()
}
