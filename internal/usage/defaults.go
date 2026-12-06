package usage

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/mschulkind-oss/bedrock-spend/bridge"
	"github.com/mschulkind-oss/tokenbadger/internal/collector"
	config "github.com/mschulkind-oss/tokenbadger/internal/discovery"
	"math/big"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

func ownedDatabase(roots []collector.Root, o Options) (string, error) {
	path := o.Database
	if path == "" {
		dir, e := config.DefaultState()
		if e != nil {
			return "", e
		}
		path = filepath.Join(dir, "usage.sqlite")
	}
	if path == ":memory:" {
		return "", errors.New("durable owned accounting path required")
	}
	if filepath.Base(path) != "usage.sqlite" {
		return "", errors.New("owned accounting identity requires stateDir/usage.sqlite")
	}
	if config.StateOverlapsSourcesCached(inventoryGuardRoots(roots, o), path) {
		return "", errors.New("accounting state overlaps sources")
	}
	if e := config.SafePath(path, false); e != nil {
		return "", e
	}
	resolved, e := resolveGeneration(path)
	if e != nil {
		return "", e
	}
	if e = validateAccounting(resolved); e != nil {
		return "", e
	}
	return resolved, nil
}

// Refresh requires the caller to hold the application writer lock.
func Refresh(ctx context.Context, roots []collector.Root, o Options) (bridge.UpdateState, error) {
	inventory := inventorySnapshot(roots, o)
	roots = inventory.Roots
	if o.Inventory != nil {
		o.Inventory = func() collector.DiscoverySnapshot { return inventory.Clone() }
	}
	for _, r := range roots {
		if o.Inventory == nil && r.Kind == collector.WorkspaceRegistration {
			if _, err := os.Stat(r.Workspace); err != nil {
				return bridge.UpdateState{}, errors.New("registered workspace unavailable")
			}
			resolved, err := filepath.EvalSymlinks(r.Workspace)
			if err != nil || resolved != filepath.Clean(r.Workspace) {
				return bridge.UpdateState{}, errors.New("linked registered workspace rejected")
			}
		}
	}
	if config.StateOverlapsSources(inventoryGuardRoots(roots, o), o.Database) {
		return bridge.UpdateState{}, errors.New("accounting state overlaps sources")
	}
	path, e := ownedDatabase(roots, o)
	if e != nil {
		return bridge.UpdateState{}, e
	}
	if e = config.EnsureState(filepath.Dir(path)); e != nil {
		return bridge.UpdateState{}, e
	}
	if o.OnTrace != nil {
		o.OnTrace(bridge.TraceEvent{Event: "usage.engine-open.started", Path: path})
	}
	engine, e := bridge.Open(ctx, path, bridge.Options{Workers: 2})
	if o.OnTrace != nil {
		o.OnTrace(bridge.TraceEvent{Event: "usage.engine-open.finished", Path: path, Err: e})
	}
	if e != nil {
		return bridge.UpdateState{}, e
	}
	defer engine.Close()
	var state bridge.UpdateState
	batch := o.Batch
	if o.OnTrace != nil {
		batch.OnTrace = o.OnTrace
	}
	for {
		state, e = engine.Advance(ctx, inventoryConfig(roots, o), batch)
		if o.OnProgress != nil {
			o.OnProgress(state)
		}
		if e != nil || state.Complete {
			return state, e
		}
		if e = ctx.Err(); e != nil {
			return state, e
		}
	}
}

type aggregate struct {
	client   clientAccumulator
	counters [4]counter
	writes   map[string]*counter
	price    Pricing
	cost     *big.Rat
	events   int64
}

func newAggregate() *aggregate {
	return &aggregate{writes: map[string]*counter{}, cost: new(big.Rat), price: Pricing{Currency: "USD", ListEstimate: true, Reasons: map[string]int64{}}}
}
func (a *aggregate) add(ctx context.Context, f fact, d diagnosticCounts) error {
	a.events++
	a.client.add(f.clientCost)
	for i, n := range []*int64{f.tokens.Input, f.tokens.Output, f.tokens.CacheRead, f.tokens.CacheWrite} {
		a.counters[i].add(n)
	}
	for k, n := range f.tokens.Writes {
		if writeKeys[k] {
			if a.writes[k] == nil {
				a.writes[k] = &counter{}
			}
			a.writes[k].add(n)
		}
	}
	p, e := pricing(ctx, []fact{f}, false, 0, d)
	if e != nil {
		return e
	}
	if len(p.KnownCostUSD) > 4096 || !safeDecimal.MatchString(p.KnownCostUSD) {
		return errors.New("invalid engine amount")
	}
	n, ok := new(big.Rat).SetString(p.KnownCostUSD)
	if !ok {
		return errors.New("invalid engine amount")
	}
	a.cost.Add(a.cost, n)
	a.price.Partial = a.price.Partial || p.Partial
	a.price.PricedEvents += p.PricedEvents
	a.price.UnpricedEvents += p.UnpricedEvents
	a.price.ExcludedEvents += p.ExcludedEvents
	a.price.ZeroUsageEvents += p.ZeroUsageEvents
	for k, n := range p.Reasons {
		a.price.Reasons[k] += n
	}
	return nil
}
func (a *aggregate) result() (Observed, Pricing) {
	o := Observed{Events: a.events, Tokens: Tokens{a.counters[0].value(), a.counters[1].value(), a.counters[2].value(), a.counters[3].value()}, Missing: Missing{a.counters[0].missing, a.counters[1].missing, a.counters[2].missing, a.counters[3].missing}, Writes: map[string]int64{}}
	for k, c := range a.writes {
		if n := c.value(); n != nil {
			o.Writes[k] = *n
		}
	}
	p := a.price
	p.KnownCostUSD = decimalString(a.cost)
	if p.KnownCostUSD == "" {
		p.KnownCostUSD = "0"
	}
	if !p.Partial {
		s := p.KnownCostUSD
		p.CostUSD = &s
	}
	return o, p
}

type streamingWindow struct {
	evidence   evidenceAccumulator
	start, end time.Time
	total      *aggregate
	groups     [3]map[identity]*aggregate
}

func newWindow(start, end time.Time) *streamingWindow {
	w := &streamingWindow{start: start, end: end, total: newAggregate()}
	for i := range w.groups {
		w.groups[i] = map[identity]*aggregate{}
	}
	return w
}
func (w *streamingWindow) add(ctx context.Context, f fact, d diagnosticCounts) error {
	if f.stamp == nil || f.stamp.Before(w.start) || !f.stamp.Before(w.end) {
		return nil
	}
	if e := w.total.add(ctx, f, d); e != nil {
		return e
	}
	for i, id := range []identity{f.model, f.agent, f.workspace} {
		if w.groups[i][id] == nil {
			if len(w.groups[i]) >= maxModelGroups-1 {
				id = identity{unknownKey, "Other / unknown"}
				d.add("history-group-limit", 1)
			}
			if w.groups[i][id] == nil {
				w.groups[i][id] = newAggregate()
			}
		}
		if e := w.groups[i][id].add(ctx, f, d); e != nil {
			return e
		}
	}
	return nil
}
func (w *streamingWindow) result() Window {
	o, p := w.total.result()
	out := Window{ClientCost: w.total.client.result(), IndependentEvidence: w.evidence.result(), Start: w.start.Format(time.RFC3339Nano), End: w.end.Format(time.RFC3339Nano), Observed: o, Pricing: p}
	out.ClientCost = combinedClient(w.total.client, w.evidence.client)
	lists := []*[]Group{&out.ByModel, &out.ByAgent, &out.ByWorkspace}
	for i, m := range w.groups {
		*lists[i] = []Group{}
		for id, a := range m {
			o, p := a.result()
			*lists[i] = append(*lists[i], Group{ClientCost: a.client.result(), Key: id.key, Name: id.name, Observed: o, Pricing: p})
		}
		sort.Slice(*lists[i], func(a, b int) bool { return (*lists[i])[a].Key < (*lists[i])[b].Key })
	}
	return out
}

// ReadReport only reads committed accounting snapshots; it never discovers sources.
func openCached(ctx context.Context, path string) (*bridge.Engine, error) {
	for attempt := 0; ; attempt++ {
		engine, e := bridge.OpenReadOnly(ctx, path)
		if e == nil {
			return engine, nil
		}
		if attempt >= 20 || !strings.Contains(e.Error(), "database is locked") {
			return nil, e
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
}
func ReadReport(ctx context.Context, roots []collector.Root, o Options) (Snapshot, bridge.UpdateState, error) {
	out := Initial("live", "uninitialized")
	inventory := inventorySnapshot(roots, o)
	roots = inventory.Roots
	o.Inventory = func() collector.DiscoverySnapshot { return inventory.Clone() }
	path, e := ownedDatabase(roots, o)
	if e != nil {
		return out, bridge.UpdateState{}, e
	}
	engine, e := openCached(ctx, path)
	if e != nil {
		return out, bridge.UpdateState{}, e
	}
	defer engine.Close()
	state, e := engine.CacheState(ctx)
	if e != nil {
		return out, state, e
	}
	zone, e := config.Zone(o.Timezone)
	if e != nil {
		return out, state, e
	}
	now := time.Now()
	if o.Now != nil {
		now = o.Now()
	}
	now = now.In(zone)
	local := now.In(zone)
	today := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, zone)
	month := time.Date(local.Year(), local.Month(), 1, 0, 0, 0, 0, zone)
	windows := []*streamingWindow{newWindow(today, now), newWindow(now.Add(-time.Hour), now), newWindow(month, now), newWindow(time.Unix(0, 0).In(zone), now)}
	if (o.From == nil) != (o.To == nil) {
		return out, state, errors.New("from and to must be paired")
	}
	if o.From != nil {
		if !o.From.Before(*o.To) {
			return out, state, errors.New("from must precede to")
		}
		windows = []*streamingWindow{newWindow(o.From.In(zone), o.To.In(zone))}
	}
	dailyStart := len(windows)
	for day := month; o.From == nil && !day.After(today); day = day.AddDate(0, 0, 1) {
		end := day.AddDate(0, 0, 1)
		if end.After(now) {
			end = now
		}
		windows = append(windows, newWindow(day, end))
	}
	d := diagnosticCounts{}
	e = engine.VisitUsage(ctx, inventoryQuery(roots, o), func(row bridge.UsageRow) error {
		facts, diag := prepareScoped([]bridge.Event{row.Event}, map[string]bridge.Price{row.Event.EventID: row.Price}, roots, true)
		for k, n := range diag {
			d.add(k, n)
		}
		for _, f := range facts {
			f.clientCost = row.ClientCostUSD
			if row.EvidenceRole != "selected-response" {
				for _, w := range windows {
					if e := w.addEvidence(row, f, d); e != nil {
						return e
					}
				}
				continue
			}
			if f.stamp == nil {
				out.UndatedEvents++
			}
			for _, w := range windows {
				if e := w.add(ctx, f, d); e != nil {
					return e
				}
			}
		}
		return nil
	})
	if e != nil {
		return out, state, e
	}
	stamp := now.UTC()
	out.GeneratedAt = &stamp
	out.Timezone = zone.String()
	out.Status = state.Phase
	if !inventory.Complete && out.Status == "ready" {
		out.Status = "updating"
	}
	out.Cache = CacheProjection(state, now, o.MaxAge)
	if !inventory.Complete {
		out.Cache.Complete = false
		out.Cache.Stale = true
	}
	for _, v := range out.Cache.Diagnostics {
		d.add(v.Code, v.Count)
	}
	if o.From == nil {
		out.Windows = &Windows{Today: windows[0].result(), LastHour: windows[1].result(), MonthToDate: windows[2].result(), AllTime: windows[3].result()}
	} else {
		out.RangeOnly = true
		r := windows[0].result()
		out.Range = &r
	}
	for _, w := range windows[dailyStart:] {
		day := w.result()
		day.Date = w.start.In(zone).Format("2006-01-02")
		out.Daily = append(out.Daily, day)
	}
	for _, diagnostic := range inventory.Diagnostics {
		d.add(diagnostic.Code, int64(diagnostic.Count))
	}
	if !inventory.Complete {
		d.add("discovery-incomplete", 1)
	}
	out.Diagnostics = d.list()
	if !state.Complete || !inventory.Complete || state.Phase == "failed" {
		if out.Range != nil {
			markPartial(out.Range)
		}
		if out.Windows != nil {
			for _, w := range []*Window{&out.Windows.Today, &out.Windows.LastHour, &out.Windows.MonthToDate, &out.Windows.AllTime} {
				markPartial(w)
			}
		}
		for i := range out.Daily {
			markPartial(&out.Daily[i])
		}
	}
	return out, state, nil
}

type durableReader func(context.Context, []collector.Root, Options) (Snapshot, bridge.UpdateState, error)

func startDurable(ctx context.Context, roots []collector.Root, o Options) *Service {
	return startDurableWithReader(ctx, roots, o, ReadReport)
}

func startDurableWithReader(ctx context.Context, roots []collector.Root, o Options, readReport durableReader) *Service {
	ctx, cancel := context.WithCancel(ctx)
	s := &Service{cancel: cancel, done: make(chan struct{})}
	if o.Demo {
		s.store(Demo(time.Now()))
		close(s.done)
		return s
	}
	if o.Inventory == nil && len(WorkspaceConfig(roots).WorkspaceRoots) == 0 {
		s.store(Initial("live", "disabled"))
		close(s.done)
		return s
	}
	s.store(Initial("live", "loading"))
	if snapshot, _, err := readReport(ctx, roots, o); err == nil {
		s.store(snapshot)
	}
	go func() {
		defer close(s.done)
		interval := o.Interval
		if interval <= 0 {
			interval = 30 * time.Second
		}
		tick := time.NewTicker(interval)
		defer tick.Stop()
		update := func() {
			begin := time.Now()
			var updateErr error
			if o.OnTrace != nil {
				o.OnTrace(bridge.TraceEvent{Event: "usage.update.started"})
				defer func() {
					o.OnTrace(bridge.TraceEvent{Event: "usage.update.finished", DurationMS: time.Since(begin).Milliseconds(), Err: updateErr})
				}()
			}
			current := inventorySnapshot(roots, o)
			roots := current.Roots
			o := o
			if o.Inventory != nil {
				o.Inventory = func() collector.DiscoverySnapshot { return current.Clone() }
			}
			path, e := ownedDatabase(roots, o)
			if e != nil {
				updateErr = e
				s.markFailure()
				return
			}
			if o.OnTrace != nil {
				o.OnTrace(bridge.TraceEvent{Event: "writer-lock.started"})
			}
			unlock, e := config.Lock(filepath.Dir(path))
			if o.OnTrace != nil {
				o.OnTrace(bridge.TraceEvent{Event: "writer-lock.finished", Err: e})
			}
			if e == nil {
				budget := o.InitialTimeout
				if budget <= 0 {
					budget = 2 * time.Minute
				}
				job, cancel := context.WithTimeout(ctx, budget)
				progressOptions := o
				progressOptions.OnProgress = func(state bridge.UpdateState) {
					defer func() {
						if o.OnProgress != nil {
							o.OnProgress(state)
						}
					}()
					// Publish cheap committed progress without running a full history
					// projection under the writer lock or spending ingestion's budget.
					// The retained usage windows stay intact until the unlocked read below.
					s.mu.RLock()
					data := append([]byte(nil), s.json...)
					s.mu.RUnlock()
					snapshot := Initial("live", state.Phase)
					_ = json.Unmarshal(data, &snapshot)
					snapshot.Status = state.Phase
					if state.Complete {
						// Accounting is committed, but these retained usage windows
						// have not been reprojected yet. Do not advertise them as ready.
						snapshot.Status = "updating"
					}
					if snapshot.Windows == nil && snapshot.Range == nil && state.Phase != "failed" {
						// Initial consumers must not mistake a progress-only update
						// for the first complete usage projection.
						snapshot.Status = "loading"
					}
					now := time.Now()
					if o.Now != nil {
						now = o.Now()
					}
					snapshot.Cache = CacheProjection(state, now, o.MaxAge)
					snapshot.Diagnostics = snapshot.Cache.Diagnostics
					s.store(snapshot)
				}
				_, e = Refresh(job, roots, progressOptions)
				cancel()
				unlock()
			}
			updateErr = e
			if o.OnTrace != nil {
				o.OnTrace(bridge.TraceEvent{Event: "projection.started"})
			}
			snapshot, _, readErr := readReport(ctx, roots, o)
			if o.OnTrace != nil {
				o.OnTrace(bridge.TraceEvent{Event: "projection.finished", Err: readErr})
			}
			if readErr != nil && updateErr == nil {
				updateErr = readErr
			}
			if readErr == nil {
				if e != nil && !errors.Is(e, config.ErrWriterBusy) && !errors.Is(e, context.DeadlineExceeded) && !errors.Is(e, context.Canceled) {
					snapshot.Status = "failed"
					if snapshot.Cache != nil {
						snapshot.Cache.Phase = "failed"
						snapshot.Cache.Stale = true
						snapshot.Cache.Complete = false
					}
					snapshot.Diagnostics = append(snapshot.Diagnostics, Diagnostic{"history-update-unavailable", 1})
				}
				if errors.Is(e, config.ErrWriterBusy) {
					snapshot.Diagnostics = append(snapshot.Diagnostics, Diagnostic{Code: "history-writer-busy", Count: 1})
				}
				s.store(snapshot)
			} else {
				if e != nil && e.Error() == "registered workspace unavailable" {
					s.markFailureCode("history-source-unavailable")
				} else {
					s.markFailure()
				}
			}
		}
		update()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				update()
			}
		}
	}()
	return s
}
func (s *Service) markFailure() { s.markFailureCode("history-cache-unavailable") }
func (s *Service) markFailureCode(code string) {
	s.mu.RLock()
	data := append([]byte(nil), s.json...)
	s.mu.RUnlock()
	snapshot := Initial("live", "unavailable")
	_ = json.Unmarshal(data, &snapshot)
	snapshot.Status = "unavailable"
	if snapshot.Cache != nil {
		snapshot.Cache.Phase = "failed"
		snapshot.Cache.Stale = true
		snapshot.Cache.Complete = false
	}
	d := diagnosticCounts{}
	for _, v := range snapshot.Diagnostics {
		d.add(v.Code, v.Count)
	}
	d.add(code, 1)
	snapshot.Diagnostics = d.list()
	if snapshot.Cache != nil {
		snapshot.Cache.Diagnostics = snapshot.Diagnostics
	}
	s.store(snapshot)
}
