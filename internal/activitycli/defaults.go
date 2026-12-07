package activitycli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"github.com/mschulkind-oss/bedrock-spend/bridge"
	"github.com/mschulkind-oss/tokenbadger/internal/collector"
	"github.com/mschulkind-oss/tokenbadger/internal/diagnostics"
	config "github.com/mschulkind-oss/tokenbadger/internal/discovery"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/price"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/project"
	quota "github.com/mschulkind-oss/tokenbadger/internal/quota/activity"
	"github.com/mschulkind-oss/tokenbadger/internal/usage"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"
)

func applicationCommand(ctx context.Context, args []string, out io.Writer) (resultErr error) {
	command := args[0]
	args = args[1:]
	action := ""
	if command == "inventory" || command == "cache" {
		if len(args) == 0 {
			return errors.New("subcommand required")
		}
		action = args[0]
		args = args[1:]
	}
	f := flag.NewFlagSet(command, flag.ContinueOnError)
	f.SetOutput(out)
	var profile, workspace, source, zone, from, to, format string
	var cached, force bool
	var maxAge, timeout time.Duration
	f.StringVar(&profile, "profile", "", "Profile name or path")
	f.StringVar(&workspace, "workspace", "", "Workspace registration")
	f.StringVar(&source, "source-root", "", "Activity-only registration")
	f.StringVar(&zone, "timezone", "", "Report timezone")
	f.StringVar(&from, "from", "", "Inclusive RFC3339 instant")
	f.StringVar(&to, "to", "", "Exclusive RFC3339 instant")
	f.StringVar(&format, "format", "human", "human or json")
	f.BoolVar(&cached, "cached", false, "Deprecated compatibility flag: reports always read the committed ledger")
	f.BoolVar(&force, "force", false, "Authorize explicit accounting maintenance")
	f.DurationVar(&maxAge, "max-age", 30*time.Second, "Freshness target")
	f.DurationVar(&timeout, "timeout", 2*time.Minute, "Foreground update deadline")
	if e := f.Parse(args); e != nil {
		return e
	}
	if f.NArg() != 0 {
		return errors.New("unexpected arguments")
	}
	if format != "human" && format != "json" {
		return errors.New("format must be human or json")
	}
	if timeout <= 0 || maxAge < 0 {
		return errors.New("invalid duration")
	}
	if profile == "" {
		var e error
		profile, e = config.DefaultPath()
		if e != nil {
			return e
		}
	}
	p, e := config.Load(profile)
	if e != nil {
		return e
	}
	if zone == "" {
		zone = p.Timezone
	}
	loc, e := config.Zone(zone)
	if e != nil {
		return e
	}
	readOnly := command == "report" || command == "inventory" && action == "list" || command == "cache" && action == "status"
	preflight := p
	// Prospective additive roots also constrain placement before any creating lock.
	if command == "inventory" && action == "add" {
		if (workspace == "") == (source == "") {
			return errors.New("choose one workspace or source-root")
		}
		path := workspace
		if source != "" {
			path = source
		}
		path, e = filepath.Abs(path)
		if e != nil {
			return e
		}
		if source != "" {
			preflight.SourceRoots = append(append([]string(nil), p.SourceRoots...), path)
		} else {
			preflight.Workspaces = append(append([]string(nil), p.Workspaces...), path)
		}
	}
	if readOnly {
		e = preflight.ValidateDiscoveryStateCached()
	} else {
		e = preflight.ValidateDiscoveryState()
	}
	if e != nil {
		return e
	}
	inventorySnapshot, e := retainedInventory(p)
	if e != nil {
		return e
	}
	roots := inventorySnapshot.Roots
	database := filepath.Join(p.StateDir, "usage.sqlite")
	if command == "inventory" {
		if action == "list" {
			if format == "human" {
				return writeInventoryHuman(out, p, loc, inventorySnapshot)
			}
			return json.NewEncoder(out).Encode(map[string]any{"profile": p, "discovery": publicDiscovery(inventorySnapshot)})
		}
		if action != "add" && action != "remove" {
			return errors.New("inventory requires add, list or remove")
		}
		if (workspace == "") == (source == "") {
			return errors.New("choose one workspace or source-root")
		}
		unlock, e := config.Lock(p.StateDir)
		if e != nil {
			return e
		}
		defer unlock()
		p, e = config.Load(profile)
		if e != nil {
			return e
		}
		path := workspace
		if source != "" {
			path = source
		}
		path, e = filepath.Abs(path)
		if e != nil {
			return e
		}
		target := &p.Workspaces
		if source != "" {
			target = &p.SourceRoots
		}
		if action == "add" {
			if !slices.Contains(*target, path) {
				*target = append(*target, path)
			}
		} else {
			*target = slices.DeleteFunc(*target, func(s string) bool { return s == path })
		}
		if _, e = p.Roots(nil, nil, ""); e != nil {
			return e
		}
		return config.Save(profile, p)
	}
	if command == "cache" {
		if action == "rebuild" {
			if !force {
				return errors.New("cache rebuild requires --force")
			}
			unlock, err := config.Lock(p.StateDir)
			if err != nil {
				return err
			}
			defer unlock()
			diagnosticLog, logErr := diagnostics.Open(p.StateDir, diagnostics.Limits{})
			if logErr != nil {
				fmt.Fprintln(os.Stderr, "durable diagnostic logging unavailable:", diagnostics.ErrorEvent("", logErr).ErrorClass)
			}
			defer diagnosticLog.Close()
			_ = diagnosticLog.Emit(diagnostics.Event{Event: "rebuild.started"})
			defer func() { _ = diagnosticLog.Emit(diagnostics.ErrorEvent("rebuild.finished", resultErr)) }()
			job, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()
			inventorySnapshot, err = p.Discover(job, inventorySnapshot)
			if err != nil {
				return err
			}
			if err = config.SaveDiscovery(p.StateDir, inventorySnapshot); err != nil {
				return err
			}
			roots = inventorySnapshot.Roots
			state, err := usage.Rebuild(job, roots, usage.Options{Database: database, OnTrace: diagnosticLog.Trace, Inventory: func() collector.DiscoverySnapshot { return inventorySnapshot.Clone() }})
			if err != nil {
				return err
			}
			projection := usage.CacheProjection(state, time.Now(), maxAge)
			if format == "human" {
				return writeCacheHuman(out, p, loc, projection, inventorySnapshot)
			}
			return json.NewEncoder(out).Encode(projection)
		}
		if action != "status" {
			return errors.New("cache requires status or rebuild")
		}
		if e = config.SafePath(database, false); e != nil {
			return e
		}
		state, e := usage.CacheStatus(ctx, roots, usage.Options{Database: database, Inventory: func() collector.DiscoverySnapshot { return inventorySnapshot.Clone() }})
		if e != nil {
			return e
		}
		stale := state.LastSuccessAt == nil || time.Since(*state.LastSuccessAt) > maxAge
		if format == "human" {
			projection := usage.CacheProjection(state, time.Now(), maxAge)
			projection.Stale = stale || !state.Complete || state.Phase != "ready"
			return writeCacheHuman(out, p, loc, projection, inventorySnapshot)
		}
		status := publicCache(state, stale)
		status["discovery"] = publicDiscovery(inventorySnapshot)
		return json.NewEncoder(out).Encode(status)
	}
	if command != "report" {
		return errors.New("unknown command")
	}

	now := time.Now()
	begin := time.Date(now.In(loc).Year(), now.In(loc).Month(), now.In(loc).Day(), 0, 0, 0, 0, loc)
	end := now
	if (from == "") != (to == "") {
		return errors.New("from and to must be paired")
	}
	if from != "" {
		begin, e = time.Parse(time.RFC3339Nano, from)
		if e != nil {
			return e
		}
		end, e = time.Parse(time.RFC3339Nano, to)
		if e != nil {
			return e
		}
	}
	if !begin.Before(end) {
		return errors.New("from must precede to")
	}
	job, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	snapshot, readErr := ledgerReport(job, p.StateDir, begin, end, loc)
	if readErr != nil {
		return readErr
	}
	state := snapshot.Cache
	inventory := []map[string]string{}
	for i, r := range roots {
		inventory = append(inventory, map[string]string{"id": fmt.Sprintf("root-%d", i+1), "label": r.Name, "kind": string(r.Kind), "path": r.Path, "workspace": r.Workspace})
	}
	retained, _ := quota.ReadRetained(filepath.Join(p.StateDir, "quota"), now)
	if format == "json" {
		return json.NewEncoder(out).Encode(map[string]any{"version": 1, "generatedAt": now.UTC(), "timezone": loc.String(), "inventory": inventory, "discovery": publicDiscovery(inventorySnapshot), "cache": state, "usage": snapshot, "quota": retained})
	}
	fmt.Fprintf(out, "%s — %s (%s)\n", begin.Format(time.RFC3339), end.Format(time.RFC3339), loc)
	if err := writeCacheHuman(out, p, loc, state, inventorySnapshot); err != nil {
		return err
	}
	if !state.Complete {
		fmt.Fprintln(out, "Incomplete ledger: missing usage is unknown, not zero; the collector is still catching up or a source is unreadable.")
	}
	if snapshot.Range != nil {
		w := snapshot.Range
		fmt.Fprintf(out, "Observed responses: %d metered\nKnown Bedrock list subtotal: $%s (partial=%t)\n", w.Observed.Events, w.Pricing.KnownCostUSD, w.Pricing.Partial)
		if w.Subscription != nil {
			fmt.Fprintln(out, subscriptionLine(w.Subscription))
		}
		if w.ClientCost != nil {
			fmt.Fprintf(out, "Client estimates: $%s across %d records (%d missing; non-additive, not catalog or invoice cost)\n", w.ClientCost.KnownUSD, w.ClientCost.Records, w.ClientCost.Missing)
		}
		if w.IndependentEvidence != nil {
			e := w.IndependentEvidence
			fmt.Fprintf(out, "Independent evidence: %d operations, %d summaries, %d diagnostics (non-additive)\n", e.Operations, e.SummaryRecords, e.DiagnosticRecords)
		}
	}
	fmt.Fprintf(out, "Quota: %s (retained observations only; sampling disabled)\n", retained.Status)
	return nil
}

func publicCache(s bridge.UpdateState, stale bool) map[string]any {
	if s.LastSuccessAt != nil && !stale {
		stale = !s.Complete || s.Phase != "ready"
	}
	c := usage.CacheProjection(s, time.Now(), 30*time.Second)
	c.Stale = stale || !s.Complete || s.Phase != "ready" || s.LastSuccessAt == nil
	b, _ := json.Marshal(c)
	m := map[string]any{}
	_ = json.Unmarshal(b, &m)
	return m
}

// ledgerReport reads the range from the existing ledger, read-only; it never creates or writes ledger state.
func ledgerReport(ctx context.Context, stateDir string, begin, end time.Time, loc *time.Location) (usage.Snapshot, error) {
	cat, err := price.Load(nil)
	if err != nil {
		return usage.Snapshot{}, fmt.Errorf("price catalog unavailable: %s", codeCatalogFailed)
	}
	r, err := ledger.OpenReadOnly(ctx, stateDir, cat)
	if err != nil {
		if errors.Is(err, ledger.ErrMissing) {
			return usage.Snapshot{}, errors.New("no usage ledger yet; run tokenbadger ledger sync, or start tokenbadger activity serve, to create it from history")
		}
		return usage.Snapshot{}, fmt.Errorf("usage ledger unavailable (%s); run tokenbadger ledger status for details", ledgerOpenCode(err))
	}
	defer r.Close()
	s, err := project.Range(ctx, r, begin, end, loc)
	if errors.Is(err, project.ErrEmptyRange) {
		return usage.Snapshot{}, errors.New("report range must contain at least one whole minute")
	}
	if err != nil {
		return usage.Snapshot{}, fmt.Errorf("usage ledger read failed: %s", codeProjectionFailed)
	}
	return s, nil
}

// observedTokens sums the known token classes, marked as a lower bound when any class is unknown.
func observedTokens(o *usage.Observed) string {
	if o.Events == 0 {
		return "0"
	}
	t := o.Tokens
	var sum int64
	partial := false
	for _, p := range []*int64{t.Input, t.Output, t.CacheRead, t.CacheWrite} {
		if p == nil {
			partial = true
			continue
		}
		sum += *p
	}
	if partial {
		return fmt.Sprintf("%d+", sum)
	}
	return fmt.Sprintf("%d", sum)
}

// subscriptionLine is the report's subscription line: tokens only, unless a response went to GitHub Copilot, whose
// estimate at Copilot's published rates is then shown and kept out of the Bedrock subtotal.
func subscriptionLine(sub *usage.Subscription) string {
	if sub.PricedEvents+sub.UnpricedEvents == 0 {
		return fmt.Sprintf("Subscription (not priced): %d responses, %s tokens", sub.Events, observedTokens(&sub.Observed))
	}
	return fmt.Sprintf("Subscription: %d responses, %s tokens; GitHub Copilot list estimate $%s (partial=%t), not in the Bedrock subtotal",
		sub.Events, observedTokens(&sub.Observed), sub.KnownCostUSD, sub.CostUSD == nil)
}
