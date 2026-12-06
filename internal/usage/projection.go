package usage

import (
	"context"
	"errors"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/mschulkind-oss/bedrock-spend/bridge"
	"github.com/mschulkind-oss/tokenbadger/internal/collector"
)

const maxModelGroups = 128
const unknownKey = "(unknown)"

var technicalID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,159}$`)
var writeKeys = map[string]bool{"5m": true, "1h": true, "30m": true, "non_1h": true, "unknown": true}
var reasonKeys = func() map[string]bool {
	keys := strings.Fields(`non-bedrock-provider provider-unknown route-evidence-conflict usage-snapshot-conflict token-count-out-of-range invalid-token-count missing-token-count responses-write-semantics-unverified token-schema-unknown cache-write-split-invalid model-price-unknown route-unknown tier-unknown route-tier-price-unsupported timestamp-unknown effective-rate-unknown effective-rate-ambiguous historical-rate-start-unverified context-band-unknown cache-ttl-unknown cache-ttl-unsupported claude-metadata-identity-conflict claude-metadata-identity-incomplete claude-metadata-ambiguous-request claude-metadata-record-conflict claude-metadata-provider-conflict claude-metadata-stale-evidence source-coverage-warning undated-usage history:stale-source history:dedupe-unverified history:parent-session-inaccessible history:dedupe-copy-unverified history:snapshot-usage-conflict history:snapshot-metadata-conflict history:failed-or-aborted-response history:project-conflict`)
	out := map[string]bool{}
	for _, key := range keys {
		out[key] = true
	}
	return out
}()

type identity struct{ key, name string }
type fact struct {
	clientCost              *string
	event                   bridge.Event // Only identity and fixed engine warnings, never raw record payloads.
	tokens                  bridge.Tokens
	price                   *bridge.Price
	stamp                   *time.Time
	model, agent, workspace identity
}
type diagnosticCounts map[string]int64

func (d diagnosticCounts) add(code string, n int64) {
	if n > 0 {
		d[code] = min(maxSafeInteger, d[code]+min(n, maxSafeInteger))
	}
}
func (d diagnosticCounts) list() []Diagnostic {
	out := []Diagnostic{}
	for code, count := range d {
		if count > 0 {
			out = append(out, Diagnostic{code, count})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Code < out[j].Code })
	return out
}
func (d diagnosticCounts) copy() diagnosticCounts {
	out := diagnosticCounts{}
	for k, v := range d {
		out[k] = v
	}
	return out
}

func WorkspaceConfig(roots []collector.Root) bridge.SourceConfig {
	config := bridge.SourceConfig{WorkspaceRoots: []string{}, NativeDefaults: false}
	seen := map[string]bool{}
	for _, root := range roots {
		if root.Kind == collector.WorkspaceRegistration && !seen[root.Workspace] {
			config.WorkspaceRoots = append(config.WorkspaceRoots, root.Workspace)
			seen[root.Workspace] = true
		}
	}
	sort.Strings(config.WorkspaceRoots)
	return config
}
func contains(root, path string) bool {
	if path == "" || !filepath.IsAbs(path) {
		return false
	}
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
func attributed(event bridge.Event, roots []collector.Root) (identity, bool) {
	paths := []string{event.SourcePath}
	for _, provenance := range event.Provenance {
		paths = append(paths, provenance.Path)
		paths = append(paths, provenance.Aliases...)
	}
	chosen := identity{}
	length := 0
	for _, root := range roots {
		if root.Kind != collector.WorkspaceRegistration {
			continue
		}
		for _, path := range paths {
			if contains(root.Workspace, path) && len(root.Workspace) > length {
				chosen = identity{root.Workspace, root.Name}
				length = len(root.Workspace)
			}
		}
	}
	return chosen, length > 0
}

// nativeGroup uses grouping hints only after the engine authorized physical
// source scope. It cannot grant IO/query authority or group outside inventory.
func nativeGroup(event bridge.Event, roots []collector.Root) (identity, bool) {
	hints := []string{}
	if event.MappedCwd != nil {
		hints = append(hints, *event.MappedCwd)
	}
	if event.Project != nil {
		hints = append(hints, *event.Project)
	}
	chosen := identity{}
	length := 0
	for _, root := range roots {
		if root.Kind != collector.WorkspaceRegistration {
			continue
		}
		for _, hint := range hints {
			if contains(root.Workspace, hint) && len(root.Workspace) > length {
				chosen = identity{root.Workspace, root.Name}
				length = len(root.Workspace)
			}
		}
	}
	return chosen, length > 0
}

func prepare(events []bridge.Event, prices map[string]bridge.Price, roots []collector.Root) ([]fact, diagnosticCounts) {
	return prepareScoped(events, prices, roots, false)
}

// authorized rows have already passed the engine's physical source scope filter.
func prepareScoped(events []bridge.Event, prices map[string]bridge.Price, roots []collector.Root, authorized bool) ([]fact, diagnosticCounts) {
	facts := make([]fact, 0, len(events))
	diagnostics := diagnosticCounts{}
	models := map[string]bool{}
	for _, event := range events {
		workspace, ok := attributed(event, roots)
		if !ok && authorized {
			workspace, ok = nativeGroup(event, roots)
		}
		if !ok && authorized {
			workspace = identity{"native:" + event.Agent, "Native " + event.Agent + " history"}
			ok = true
		}
		if !ok {
			diagnostics.add("history-outside-inventory", 1)
			continue
		}
		model := identity{unknownKey, "Unknown model"}
		if event.Model != nil && *event.Model != "" {
			if technicalID.MatchString(*event.Model) {
				model = identity{*event.Model, *event.Model}
			} else {
				diagnostics.add("history-model-unknown", 1)
			}
		}
		if model.key != unknownKey && !models[model.key] {
			if len(models) >= maxModelGroups-1 {
				model = identity{unknownKey, "Unknown model"}
				diagnostics.add("history-group-limit", 1)
			} else {
				models[model.key] = true
			}
		}
		agent := identity{unknownKey, "Unknown harness"}
		switch event.Agent {
		case "pi":
			agent = identity{"pi", "Pi"}
		case "claude":
			agent = identity{"claude", "Claude"}
		case "codex":
			agent = identity{"codex", "Codex"}
		case "opencode":
			agent = identity{"opencode", "OpenCode"}
		}
		var stamp *time.Time
		if event.Timestamp != nil {
			if parsed, err := time.Parse(time.RFC3339Nano, *event.Timestamp); err == nil {
				utc := parsed.UTC()
				stamp = &utc
			}
		}
		var price *bridge.Price
		if original, ok := prices[event.EventID]; ok {
			projected := bridge.Price{Status: original.Status, KnownCostUSD: original.KnownCostUSD, CostUSD: original.CostUSD, Reasons: original.Reasons, Tokens: original.Tokens, UnpricedTokens: original.UnpricedTokens}
			price = &projected
		}
		facts = append(facts, fact{event: bridge.Event{EventID: event.EventID, Warnings: event.Warnings}, tokens: event.Tokens, price: price, stamp: stamp, model: model, agent: agent, workspace: workspace})
	}
	return facts, diagnostics
}
func query(now time.Time) bridge.ReportQuery {
	return bridge.ReportQuery{Now: now.UTC(), Timezone: "UTC", Mode: "best_available", FromDate: "1970-01-01", ToDate: now.UTC().Format("2006-01-02")}
}

type counter struct {
	sum, missing   int64
	seen, overflow bool
}

func (c *counter) add(n *int64) {
	if n == nil || *n < 0 {
		c.missing++
		return
	}
	c.seen = true
	if *n > maxSafeInteger-c.sum {
		c.overflow = true
		return
	}
	c.sum += *n
}
func (c counter) value() *int64 {
	if !c.seen || c.overflow {
		return nil
	}
	n := c.sum
	return &n
}
func observed(facts []fact, diagnostics diagnosticCounts) Observed {
	var input, output, read, write counter
	writes := map[string]*counter{}
	for _, fact := range facts {
		input.add(fact.tokens.Input)
		output.add(fact.tokens.Output)
		read.add(fact.tokens.CacheRead)
		write.add(fact.tokens.CacheWrite)
		for key, n := range fact.tokens.Writes {
			if writeKeys[key] {
				if writes[key] == nil {
					writes[key] = &counter{}
				}
				writes[key].add(n)
			}
		}
	}
	totals := map[string]int64{}
	for key, c := range writes {
		if value := c.value(); value != nil {
			totals[key] = *value
		}
		if c.overflow {
			diagnostics.add("history-counter-overflow", 1)
		}
	}
	for _, c := range []counter{input, output, read, write} {
		if c.overflow {
			diagnostics.add("history-counter-overflow", 1)
		}
	}
	return Observed{Events: int64(len(facts)), Tokens: Tokens{input.value(), output.value(), read.value(), write.value()}, Missing: Missing{input.missing, output.missing, read.missing, write.missing}, Writes: totals}
}
func pricing(ctx context.Context, facts []fact, coverage bool, undated int64, diagnostics diagnosticCounts) (Pricing, error) {
	events := make([]bridge.Event, 0, len(facts))
	prices := make(map[string]bridge.Price, len(facts))
	for _, fact := range facts {
		events = append(events, fact.event)
		if fact.price != nil {
			prices[fact.event.EventID] = *fact.price
		}
	}
	summary, err := bridge.SummarizeSelected(ctx, events, prices, coverage, undated)
	if err != nil {
		return Pricing{}, err
	}
	reasons := map[string]int64{}
	for key, count := range summary.UnpricedReasons {
		if reasonKeys[key] {
			reasons[key] = min(count, maxSafeInteger)
		} else {
			diagnostics.add("history-pricing-reason-unknown", 1)
		}
	}
	out := Pricing{Currency: "USD", ListEstimate: true, KnownCostUSD: summary.KnownCostUSD, CostUSD: summary.CostUSD, Partial: summary.Partial, PricedEvents: summary.PricedEvents, UnpricedEvents: summary.UnpricedEvents, ExcludedEvents: summary.ExcludedEvents, ZeroUsageEvents: summary.ZeroUsageEvents, Reasons: reasons}
	// Unlike the legacy Bedrock-only summary, this public interface estimates the
	// whole observed group. Excluded provider costs are unknown, never measured zero.
	if out.ExcludedEvents > 0 {
		out.CostUSD = nil
		out.Partial = true
		out.Reasons["non-bedrock-provider"] = out.ExcludedEvents
	}
	if out.UnpricedEvents > 0 {
		out.CostUSD = nil
		out.Partial = true
	}
	return out, nil
}
func groups(ctx context.Context, facts []fact, dimension func(fact) identity, coverage bool, undated int64, diagnostics diagnosticCounts) ([]Group, error) {
	grouped := map[string][]fact{}
	names := map[string]string{}
	for _, fact := range facts {
		id := dimension(fact)
		grouped[id.key] = append(grouped[id.key], fact)
		names[id.key] = id.name
	}
	keys := make([]string, 0, len(grouped))
	for key := range grouped {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := make([]Group, 0, len(keys))
	for _, key := range keys {
		price, err := pricing(ctx, grouped[key], coverage, undated, diagnostics)
		if err != nil {
			return nil, err
		}
		out = append(out, Group{Key: key, Name: names[key], Observed: observed(grouped[key], diagnostics), Pricing: price})
	}
	return out, nil
}
func window(ctx context.Context, bounds bridge.Window, facts []fact, coverage bool, undated int64, diagnostics diagnosticCounts) (Window, error) {
	begin, err := time.Parse(time.RFC3339Nano, bounds.Start)
	if err != nil {
		return Window{}, err
	}
	end, err := time.Parse(time.RFC3339Nano, bounds.End)
	if err != nil {
		return Window{}, err
	}
	selected := []fact{}
	for i, fact := range facts {
		if i%256 == 0 {
			if err := ctx.Err(); err != nil {
				return Window{}, err
			}
		}
		if fact.stamp != nil && !fact.stamp.Before(begin) && fact.stamp.Before(end) {
			selected = append(selected, fact)
		}
	}
	out := Window{Start: bounds.Start, End: bounds.End, Date: bounds.Date, Observed: observed(selected, diagnostics)}
	out.Pricing, err = pricing(ctx, selected, coverage, undated, diagnostics)
	if err != nil {
		return out, err
	}
	out.ByModel, err = groups(ctx, selected, func(f fact) identity { return f.model }, coverage, undated, diagnostics)
	if err != nil {
		return out, err
	}
	out.ByAgent, err = groups(ctx, selected, func(f fact) identity { return f.agent }, coverage, undated, diagnostics)
	if err != nil {
		return out, err
	}
	out.ByWorkspace, err = groups(ctx, selected, func(f fact) identity { return f.workspace }, coverage, undated, diagnostics)
	return out, err
}
func coverage(report bridge.Report, diagnostics diagnosticCounts) bool {
	partial := false
	for _, warning := range report.CoverageWarnings {
		switch warning.Code {
		case "no-history-sources":
			diagnostics.add("history-no-sources", 1)
		case "missing-root", "unreadable-directory", "unreadable-source", "symlink-outside-root":
			partial = true
			diagnostics.add("history-source-unavailable", 1)
		default:
			partial = true
			diagnostics.add("history-source-warning", 1)
		}
	}
	if report.ClaudeMetadata != nil {
		for range report.ClaudeMetadata.Diagnostics {
			diagnostics.add("history-source-warning", 1)
		}
	}
	return partial
}
func project(ctx context.Context, now time.Time, report bridge.Report, facts []fact, initial diagnosticCounts) (Snapshot, error) {
	out := Initial("live", "ready")
	utc := now.UTC()
	out.GeneratedAt = &utc
	diagnostics := initial.copy()
	partial := coverage(report, diagnostics)
	for _, fact := range facts {
		if fact.stamp == nil {
			out.UndatedEvents++
		}
	}
	if out.UndatedEvents > 0 {
		diagnostics.add("history-undated", out.UndatedEvents)
	}
	if report.DateRange == nil || len(report.Daily) > 31 {
		return out, errors.New("history report bounds unavailable")
	}
	windows := []bridge.Window{report.Today, report.LastHour, report.MonthToDate, *report.DateRange}
	projected := []Window{}
	for _, bounds := range windows {
		w, err := window(ctx, bounds, facts, partial, out.UndatedEvents, diagnostics)
		if err != nil {
			return out, err
		}
		projected = append(projected, w)
	}
	out.Windows = &Windows{Today: projected[0], LastHour: projected[1], MonthToDate: projected[2], AllTime: projected[3]}
	for _, bounds := range report.Daily {
		w, err := window(ctx, bounds, facts, partial, out.UndatedEvents, diagnostics)
		if err != nil {
			return out, err
		}
		out.Daily = append(out.Daily, w)
	}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	out.Diagnostics = diagnostics.list()
	return out, nil
}
