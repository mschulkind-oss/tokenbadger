package activity

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"math"
	"os"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"
)

type Options struct {
	Inventory       func() []string
	StateDir        string
	HomeDir         string
	ClaudeConfigDir string
	WorkspaceRoots  []string
	Demo            bool
	// Labels maps a window id to an owner-set display label. It applies to
	// windows produced from now on; stored history is not rewritten.
	Labels   map[string]string
	Interval time.Duration
	Timeout  time.Duration
	Now      func() time.Time
}
type Service struct {
	mu       sync.RWMutex
	snapshot []byte
	history  []byte
	closeErr error
	cancel   context.CancelFunc
	done     chan struct{}
}
type accountState struct {
	source                    credentialSource
	latest, current, previous *Observation
	inGap                     bool
	consecutiveFailures       int
	shapeEmitted              bool
	lastShape                 map[string]string
	lastShapeOmitted          int
}
type sampler func(context.Context, string, time.Time, time.Duration) (providerResponse, error)
type cachedSample struct {
	response          providerResponse
	err               error
	started, observed time.Time
}

func Start(ctx context.Context, options Options) *Service {
	return start(ctx, options, requestClaude, "", "")
}
func start(ctx context.Context, options Options, call sampler, lockDir, stateDir string) *Service {
	if options.Now == nil {
		options.Now = time.Now
	}
	if options.Interval <= 0 {
		options.Interval = DefaultClaudePollInterval
	}
	if options.Timeout <= 0 {
		options.Timeout = 15 * time.Second
	}
	if options.HomeDir == "" {
		options.HomeDir, _ = os.UserHomeDir()
	}
	if stateDir != "" {
		options.StateDir = stateDir
	}
	ctx, cancel := context.WithCancel(ctx)
	s := &Service{cancel: cancel, done: make(chan struct{})}
	if options.Demo {
		s.store(Demo(options.Now()), History{SchemaVersion: SchemaVersion, Mode: "demo", GeneratedAt: options.Now().UTC(), Observations: []Observation{}, Diagnostics: []Diagnostic{}})
		close(s.done)
		return s
	}
	initial := Initial("live", "loading")
	initial.GeneratedAt = options.Now().UTC()
	s.store(initial, History{SchemaVersion: SchemaVersion, Mode: "live", GeneratedAt: options.Now().UTC(), Observations: []Observation{}, Diagnostics: []Diagnostic{}})
	go s.run(ctx, options, call, lockDir)
	return s
}
func (s *Service) JSON() []byte {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]byte(nil), s.snapshot...)
}
func (s *Service) HistoryJSON() []byte {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]byte(nil), s.history...)
}
func (s *Service) Close() error {
	s.cancel()
	<-s.done
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.closeErr
}
func (s *Service) store(snapshot Snapshot, history History) {
	snapshot, history = boundedProjection(snapshot, history)
	data, err := json.Marshal(snapshot)
	if err != nil {
		return
	}
	hdata, err := json.Marshal(history)
	if err != nil {
		return
	}
	s.mu.Lock()
	s.snapshot = append([]byte(nil), data...)
	s.history = append([]byte(nil), hdata...)
	s.mu.Unlock()
}
func (s *Service) run(ctx context.Context, o Options, call sampler, lockDir string) {
	defer close(s.done)
	if call == nil {
		call = requestClaude
	}
	j, historyObs, err := openJournalAt(o.StateDir, lockDir, o.Now())
	if err != nil {
		code := "storage-unavailable"
		status := "unavailable"
		if strings.Contains(err.Error(), "poller lock unavailable") {
			code = "poller-owned"
			status = "disabled"
		}
		snap := Initial("live", status)
		snap.GeneratedAt = o.Now().UTC()
		snap.Diagnostics = []Diagnostic{{Code: code, Count: 1}}
		s.store(snap, History{SchemaVersion: SchemaVersion, Mode: "live", GeneratedAt: snap.GeneratedAt, Observations: []Observation{}, Truncated: true, Diagnostics: snap.Diagnostics})
		if status == "unavailable" {
			s.setCloseErr(errors.New("quota storage unavailable"))
		}
		return
	}
	defer j.close()
	if o.Inventory != nil {
		o.WorkspaceRoots = append([]string(nil), o.Inventory()...)
	}
	sources, discDiag := discover(o)
	runID := randomID()
	states := make([]*accountState, 0, len(sources))
	for _, src := range sources {
		states = append(states, &accountState{source: src})
	}
	hydrateAccountStates(states, historyObs)
	observations := historyObs
	var diagnostics = append([]Diagnostic{}, j.diagnostics...)
	diagnostics = append(diagnostics, discDiag...)
	if len(states) == 0 {
		diagnostics = incrementDiagnostic(diagnostics, "credentials-unavailable")
	}
	base := o.Interval
	period := base
	successStreak := 0
	attemptSequence := 0
	for {
		if ctx.Err() != nil {
			return
		}
		cycleStarted := o.Now().UTC()
		if o.Inventory != nil {
			o.WorkspaceRoots = append([]string(nil), o.Inventory()...)
			sources, _ := discover(o)
			current := make([]*accountState, 0, len(sources))
			for _, source := range sources {
				var found *accountState
				for _, state := range states {
					if state.source.key == source.key && state.source.path == source.path {
						found = state
						break
					}
				}
				if found == nil {
					found = &accountState{source: source}
				}
				current = append(current, found)
			}
			states = current
		}
		cycleFailed := false
		sampleCache := map[string]cachedSample{}
		for _, state := range states {
			if ctx.Err() != nil {
				return
			}
			now := o.Now().UTC()
			token, credStatus := readCredential(state.source, o.HomeDir, credentialRoots(o), now)
			response := providerResponse{}
			status := credStatus
			started := now
			observed := now
			var callErr error
			if status == "ok" {
				cached, exists := sampleCache[token]
				if exists {
					response, callErr, started, observed = cached.response, cached.err, cached.started, cached.observed
				} else {
					reqCtx, cancel := context.WithTimeout(ctx, o.Timeout)
					response, callErr = call(reqCtx, token, now, o.Timeout)
					cancel()
					observed = o.Now().UTC()
					sampleCache[token] = cachedSample{response: response, err: callErr, started: started, observed: observed}
				}
				if callErr != nil {
					if errors.Is(callErr, errInvalidProviderResponse) {
						status = "invalid_response"
					} else {
						status = "transport_error"
					}
				} else if response.status == 401 || response.status == 403 {
					status = "credentials_expired"
				} else if response.status == 429 || response.status < 200 || response.status >= 300 {
					status = "http_error"
				} else {
					status = "ok"
				}
			}
			retry := response.retryAfter
			if status != "ok" {
				cycleFailed = true
			}
			period = adjustPeriod(period, base, status, retry, &state.consecutiveFailures, &successStreak, response.status)
			var httpStatus *int
			if response.status > 0 {
				httpStatus = intPtr(response.status)
			}
			attemptSequence++
			nextAttempt := observed.Add(period)
			if status == "ok" {
				nextAttempt = started.Add(period)
				if nextAttempt.Before(observed) {
					nextAttempt = observed
				}
			}
			duration := observed.Sub(started).Seconds()
			if duration < 0 {
				duration = 0
			}
			obs := Observation{SchemaVersion: SchemaVersion, ID: runID + "-" + itoa(attemptSequence), RunID: runID, Provider: "claude", AccountKey: state.source.key, AccountLabel: state.source.label, Identity: "unverified", StartedAt: started, ObservedAt: observed, Status: status, HTTPStatus: httpStatus, RetryAfterSeconds: retry, NextAttemptAt: nextAttempt, DurationSeconds: duration, Windows: []Window{}, Edges: []Edge{}, ExtraUsage: nil}
			if status == "ok" {
				obs.Windows = relabeled(response.result.windows, o.Labels)
				obs.ExtraUsage = response.result.extra
				obs.IgnoredKeys = response.result.ignoredKeys
				obs.IgnoredKeysOmitted = response.result.ignoredKeysOmitted
				shape, shapeOmitted := response.result.ignoredShape, response.result.ignoredShapeOmitted
				if !state.shapeEmitted || shapeOmitted != state.lastShapeOmitted || !reflect.DeepEqual(shape, state.lastShape) {
					obs.IgnoredShape, obs.IgnoredShapeOmitted = shape, shapeOmitted
				}
				state.shapeEmitted, state.lastShape, state.lastShapeOmitted = true, shape, shapeOmitted
			}
			attachObservationEdges(state, &obs)
			if err := j.append(obs); err != nil {
				s.storageFailed(o, states, observations, diagnostics)
				s.setCloseErr(errors.New("quota storage unavailable"))
				return
			}
			observations = append(observations, obs)
			if len(observations) > MaxObservations {
				observations = observations[len(observations)-MaxObservations:]
				j.truncated = true
			}
		}
		generated := o.Now().UTC()
		sortObservations(observations)
		visibleObservations := recentObservations(observations, generated)
		truncated := j.truncated || len(visibleObservations) < len(observations)
		snapshot := makeSnapshot(generated, states, diagnostics)
		snapshot.Retention.Truncated = truncated
		for _, provider := range []string{"openai", "bedrock", "gemini", "other"} {
			snapshot.Accounts = append(snapshot.Accounts, Account{Provider: provider, AccountKey: provider, AccountLabel: strings.ToUpper(provider), Identity: "unverified", Coverage: "unsupported", Freshness: "unknown"})
		}
		sort.Slice(snapshot.Accounts, func(i, j int) bool {
			if snapshot.Accounts[i].Provider != snapshot.Accounts[j].Provider {
				return snapshot.Accounts[i].Provider < snapshot.Accounts[j].Provider
			}
			return snapshot.Accounts[i].AccountKey < snapshot.Accounts[j].AccountKey
		})
		history := History{SchemaVersion: SchemaVersion, Mode: "live", GeneratedAt: generated, Observations: visibleObservations, Truncated: truncated, Diagnostics: append([]Diagnostic{}, diagnostics...)}
		s.store(snapshot, history)
		delay := cycleDelay(period, o.Now().UTC().Sub(cycleStarted), len(states) > 0, cycleFailed)
		if delay == 0 {
			select {
			case <-ctx.Done():
				return
			default:
				continue
			}
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}
func (s *Service) setCloseErr(err error) { s.mu.Lock(); s.closeErr = err; s.mu.Unlock() }
func (s *Service) storageFailed(o Options, states []*accountState, history []Observation, diags []Diagnostic) {
	now := o.Now().UTC()
	snap := makeSnapshot(now, states, incrementDiagnostic(diags, "storage-unavailable"))
	snap.Status = "unavailable"
	for i := range snap.Accounts {
		snap.Accounts[i].Freshness = "unavailable"
	}
	s.store(snap, History{SchemaVersion: SchemaVersion, Mode: "live", GeneratedAt: now, Observations: history, Truncated: true, Diagnostics: incrementDiagnostic(diags, "storage-unavailable")})
}
func makeSnapshot(now time.Time, states []*accountState, diags []Diagnostic) Snapshot {
	s := Initial("live", "ready")
	s.GeneratedAt = now.UTC()
	s.Diagnostics = append([]Diagnostic{}, diags...)
	for _, st := range states {
		a := Account{Provider: "claude", AccountKey: st.source.key, AccountLabel: st.source.label, Identity: "unverified", Coverage: "supported", Freshness: "unknown"}
		if st.latest != nil {
			x := *st.latest
			a.Latest = &x
			a.NextAttemptAt = timePtr(x.NextAttemptAt)
			if x.Status != "ok" {
				a.Freshness = "unavailable"
			} else if st.current != nil {
				age := now.Sub(st.current.ObservedAt)
				if age < -5*time.Second {
					a.Freshness = "unknown"
					s.Diagnostics = incrementDiagnostic(s.Diagnostics, "clock-skew")
				} else if age <= DefaultClaudePollInterval+60*time.Second {
					a.Freshness = "fresh"
				} else {
					a.Freshness = "stale"
				}
			}
		} else {
			a.Coverage = "missing_credentials"
		}
		if st.current != nil {
			x := *st.current
			a.Current = &x
		}
		if st.previous != nil {
			x := *st.previous
			a.Previous = &x
		}
		if st.latest != nil && st.latest.Status == "credentials_missing" {
			a.Coverage = "missing_credentials"
		}
		s.Accounts = append(s.Accounts, a)
	}
	return s
}
func compareExtra(a, b *ExtraUsage) []Edge {
	if a == nil && b == nil {
		return nil
	}
	var out []Edge
	if a == nil || b == nil {
		out = append(out, edge("extra_usage", "availability_changed", nil))
		return out
	}
	if !sameBool(a.Enabled, b.Enabled) || !sameBool(a.UserDisabled, b.UserDisabled) || !sameBool(a.SpendLimitReached, b.SpendLimitReached) {
		out = append(out, edge("extra_usage", "availability_changed", nil))
	}
	if !sameFloat(a.UtilizationPercent, b.UtilizationPercent) || !sameFloat(a.UsedCredits, b.UsedCredits) {
		out = append(out, edge("extra_usage", "usage_changed", nil))
	}
	if !sameFloat(a.MonthlyLimit, b.MonthlyLimit) || !sameInt(a.DecimalPlaces, b.DecimalPlaces) || !sameString(a.Currency, b.Currency) {
		out = append(out, edge("extra_usage", "limit_changed", nil))
	}
	sortEdges(out)
	return out
}
func cycleDelay(period, elapsed time.Duration, hasSources, failed bool) time.Duration {
	if !hasSources || failed {
		return period
	}
	if elapsed >= period {
		return 0
	}
	if elapsed < 0 {
		return period
	}
	return period - elapsed
}
func adjustPeriod(period, base time.Duration, status string, retry *float64, failures, successes *int, httpStatus int) time.Duration {
	if status != "ok" {
		*successes = 0
		*failures++
		floor := max(base, 5*time.Second)
		capDur := 900 * time.Second
		if httpStatus == 429 {
			floor = claude429BaseBackoff
			capDur = claude429MaxBackoff
		} else if status == "credentials_missing" || status == "credentials_invalid" || status == "credentials_expired" {
			floor = 60 * time.Second
		}
		back := time.Duration(float64(floor) * math.Pow(2, float64(min(*failures-1, 10))))
		if back > capDur {
			back = capDur
		}
		if back > period {
			period = back
		}
		if retry != nil && durationFromSeconds(*retry) > period {
			period = durationFromSeconds(*retry)
		}
	} else {
		*failures = 0
		*successes++
		if *successes >= 12 && period > base {
			period = max(base, period/2)
			*successes = 0
		}
	}
	return max(base, period)
}
func durationFromSeconds(seconds float64) time.Duration {
	maxSeconds := float64(int64(^uint64(0)>>1)) / float64(time.Second)
	if seconds >= maxSeconds {
		return time.Duration(int64(^uint64(0) >> 1))
	}
	return time.Duration(seconds * float64(time.Second))
}
func hydrateAccountStates(states []*accountState, history []Observation) {
	if len(states) == 0 || len(history) == 0 {
		return
	}
	byAccount := make(map[string]*accountState, len(states))
	for _, st := range states {
		byAccount[st.source.key] = st
	}
	for _, obs := range history {
		st, ok := byAccount[obs.AccountKey]
		if !ok {
			continue
		}
		obsCopy := obs
		if obsCopy.Status == "ok" {
			st.previous = st.current
			st.current = &obsCopy
			st.inGap = false
			if !st.shapeEmitted || len(obsCopy.IgnoredShape) > 0 || obsCopy.IgnoredShapeOmitted > 0 {
				st.shapeEmitted = true
				st.lastShape = maps.Clone(obsCopy.IgnoredShape)
				st.lastShapeOmitted = obsCopy.IgnoredShapeOmitted
			}
		} else if st.current != nil {
			st.inGap = true
		}
		st.latest = &obsCopy
	}
}

func attachObservationEdges(state *accountState, obs *Observation) {
	if state.current != nil {
		obs.PreviousSuccessAt = timePtr(state.current.ObservedAt)
	}
	if obs.Status == "ok" {
		obs.Windows = normalizedWindows(obs.Windows)
		if state.current == nil {
			if len(obs.Windows) > 0 {
				for _, w := range obs.Windows {
					obs.Edges = append(obs.Edges, edge(w.ID, "baseline", nil))
				}
			} else {
				obs.Edges = append(obs.Edges, Edge{Kind: "baseline"})
			}
			if obs.ExtraUsage != nil {
				obs.Edges = append(obs.Edges, edge("extra_usage", "baseline", nil))
			}
		} else {
			obs.Edges = compareWindows(state.current.Windows, obs.Windows, state.latest == state.current)
			obs.Edges = append(obs.Edges, compareExtra(state.current.ExtraUsage, obs.ExtraUsage)...)
		}
		if state.inGap {
			obs.Edges = append(obs.Edges, Edge{Kind: "gap_recovered"})
			state.inGap = false
		}
		state.previous = state.current
		state.current = obs
	} else if state.current != nil && !state.inGap {
		obs.Edges = append(obs.Edges, Edge{Kind: "gap_started"})
		state.inGap = true
	}
	state.latest = obs
	sortEdges(obs.Edges)
}
func sortObservations(observations []Observation) {
	sort.Slice(observations, func(i, j int) bool {
		if observations[i].ObservedAt.Equal(observations[j].ObservedAt) {
			return observations[i].ID < observations[j].ID
		}
		return observations[i].ObservedAt.Before(observations[j].ObservedAt)
	})
}
func recentObservations(observations []Observation, now time.Time) []Observation {
	cutoff := now.UTC().AddDate(0, 0, -RetentionDays)
	out := make([]Observation, 0, len(observations))
	for _, obs := range observations {
		if !obs.ObservedAt.Before(cutoff) {
			out = append(out, obs)
		}
	}
	return out
}
func sameInt(a, b *int) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}
func intPtr(n int) *int { return &n }
func incrementDiagnostic(ds []Diagnostic, code string) []Diagnostic {
	out := append([]Diagnostic{}, ds...)
	for i := range out {
		if out[i].Code == code {
			if out[i].Count < diagnosticCountLimit() {
				out[i].Count++
			}
			return out
		}
	}
	return append(out, Diagnostic{Code: code, Count: 1})
}
func randomID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "run-unavailable"
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	hexadecimal := hex.EncodeToString(b)
	return hexadecimal[0:8] + "-" + hexadecimal[8:12] + "-" + hexadecimal[12:16] + "-" + hexadecimal[16:20] + "-" + hexadecimal[20:32]
}
