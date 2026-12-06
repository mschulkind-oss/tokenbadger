package spend

import (
	"context"
	"fmt"
	"math/big"
	"sort"
	"strings"
)

const selectionVersion = "adapter1-selection3"

// Adapter changes affect snapshot ranking as well as dollars. A version change
// re-normalizes/reselects stored usage exactly once, without opening histories.
func ensureSelectionVersion(ctx context.Context, tx sqlRunner) error {
	var version string
	if err := tx.QueryRowContext(ctx, "SELECT value FROM settings WHERE key='selection_version'").Scan(&version); err != nil && err.Error() != "sql: no rows in result set" {
		return err
	}
	if version == encode(selectionVersion) {
		return nil
	}
	sources, err := loadSources(ctx, tx)
	if err != nil {
		return err
	}
	var attr string
	if err = tx.QueryRowContext(ctx, "SELECT value FROM settings WHERE key='attribution'").Scan(&attr); err != nil && err.Error() != "sql: no rows in result set" {
		return err
	}
	d := discovery{}
	if attr != "" {
		if err = decode(attr, &d); err != nil {
			return err
		}
	}
	keys, fps := map[string]bool{}, map[string]bool{}
	rows, err := tx.QueryContext(ctx, "SELECT DISTINCT primary_key,fingerprint FROM observations")
	if err != nil {
		return err
	}
	for rows.Next() {
		var key, fp string
		if err = rows.Scan(&key, &fp); err != nil {
			rows.Close()
			return err
		}
		keys[key] = true
		if fp != "" {
			fps[fp] = true
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	stats := ScanStats{metadataPairs: map[joinKey]bool{}, metadataRequests: map[string]bool{}}
	engine := Engine{}
	if err = engine.reselect(ctx, tx, sources, d, keys, fps, &stats); err != nil {
		return err
	}
	if err = reconcileClaudeMetadata(ctx, tx, &stats); err != nil {
		return err
	}
	return setting(ctx, tx, "selection_version", selectionVersion)
}

func sessionPaths(sources map[string]source) map[string]string {
	paths := []string{}
	for p := range sources {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	sessions := map[string]string{}
	for _, p := range paths {
		if id := str(meta(sources[p].Header["id"])); id != "" {
			sessions[id] = p
		}
	}
	return sessions
}
func ancestor(path string, sources map[string]source, sessions map[string]string) (string, bool) {
	seen := map[string]bool{}
	for {
		s, ok := sources[path]
		if !ok || seen[path] {
			return path, true
		}
		seen[path] = true
		parent := str(meta(s.Header["parentSession"]))
		if parent == "" {
			return path, false
		}
		target := sessions[parent]
		if target == "" {
			target = canonical(parent)
		}
		if _, ok := sources[target]; !ok {
			return path, true
		}
		path = target
	}
}
func placeholders(n int) string { return strings.TrimRight(strings.Repeat("?,", n), ",") }
func sortedKeys(m map[string]bool) []string {
	ss := []string{}
	for s := range m {
		ss = append(ss, s)
	}
	sort.Strings(ss)
	return ss
}
func (e *Engine) reselect(ctx context.Context, tx sqlRunner, sources map[string]source, d discovery, keys, fps map[string]bool, stats *ScanStats) error {
	if stats.metadataPairs == nil {
		stats.metadataPairs = map[joinKey]bool{}
	}
	if stats.metadataRequests == nil {
		stats.metadataRequests = map[string]bool{}
	}
	if len(keys) == 0 && len(fps) == 0 {
		return nil
	}
	obs := map[string]observation{}
	seenKeys, seenFP := map[string]bool{}, map[string]bool{}
	for {
		pending := false
		for _, kind := range []string{"primary_key", "fingerprint"} {
			set, seen := keys, seenKeys
			if kind == "fingerprint" {
				set, seen = fps, seenFP
			}
			todo := []string{}
			for _, s := range sortedKeys(set) {
				if !seen[s] {
					todo = append(todo, s)
					seen[s] = true
				}
			}
			if len(todo) > 0 {
				pending = true
			}
			for i := 0; i < len(todo); i += 400 {
				part := todo[i:min(i+400, len(todo))]
				args := []any{}
				for _, s := range part {
					args = append(args, s)
				}
				rows, err := tx.QueryContext(ctx, "SELECT path,offset,primary_key,fingerprint,fact FROM observations WHERE "+kind+" IN ("+placeholders(len(part))+")", args...)
				if err != nil {
					return err
				}
				for rows.Next() {
					var o observation
					var fact string
					if err = rows.Scan(&o.Path, &o.Offset, &o.Key, &o.FP, &fact); err != nil {
						rows.Close()
						return err
					}
					id := fmt.Sprintf("%s:%d", o.Path, o.Offset)
					if _, ok := obs[id]; !ok {
						if err = decode(fact, &o.Event); err != nil {
							rows.Close()
							return err
						}
						tokens, validation := normalize(o.Event.RawUsage, o.Event.Schema)
						o.Event.Tokens = tokens
						warnings := append([]string{}, validation...)
						for _, w := range o.Event.Warnings {
							switch w {
							case "timestamp-unknown", "missing-session-header", "dedupe-unverified", "failed-or-aborted-response":
								warnings = append(warnings, w)
							}
						}
						o.Event.Warnings = unique(warnings)
						stats.ObservationsDecoded++
						obs[id] = o
						keys[o.Key] = true
						if o.FP != "" {
							fps[o.FP] = true
						}
					}
				}
				err = rows.Err()
				rows.Close()
				if err != nil {
					return err
				}
			}
		}
		if !pending {
			break
		}
	}
	list := make([]observation, 0, len(obs))
	for _, o := range obs {
		list = append(list, o)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].Path != list[j].Path {
			return list[i].Path < list[j].Path
		}
		return list[i].Offset < list[j].Offset
	})
	affected := map[string]bool{}
	for k := range keys {
		var id string
		err := tx.QueryRowContext(ctx, "SELECT id FROM selected_requests WHERE id=?", k).Scan(&id)
		if err == nil {
			affected[id] = true
		} else if err.Error() != "sql: no rows in result set" {
			return err
		}
	}
	for _, o := range list {
		var id string
		if err := tx.QueryRowContext(ctx, "SELECT request FROM request_members WHERE path=? AND offset=?", o.Path, o.Offset).Scan(&id); err == nil {
			affected[id] = true
		} else if err.Error() != "sql: no rows in result set" {
			return err
		}
	}
	// Clear all prior contributions before replacing membership/selected ownership.
	for _, id := range sortedKeys(affected) {
		if err := seedRequestPairs(ctx, tx, id, stats.metadataPairs); err != nil {
			return err
		}
		if err := removePrice(ctx, tx, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM selected_requests WHERE id=?", id); err != nil {
			return err
		}
	}
	selected, err := selectEvents(ctx, tx, list, sources, d)
	if err != nil {
		return err
	}
	for _, ev := range selected {
		stats.RequestsReselected++
		if _, err = tx.ExecContext(ctx, "INSERT INTO selected_requests(id,event) VALUES(?,?)", ev.EventID, encode(ev)); err != nil {
			return err
		}
		for _, p := range ev.Provenance {
			if _, err = tx.ExecContext(ctx, "INSERT OR REPLACE INTO request_members(path,offset,request) VALUES(?,?,?)", p.Path, p.Offset, ev.EventID); err != nil {
				return err
			}
		}
		stats.metadataRequests[ev.EventID] = true
		if ev.Agent == "claude" {
			if err = refreshClaudeIdentity(ctx, tx, ev.EventID, stats.metadataPairs); err != nil {
				return err
			}
		}

	}
	return nil
}
func selectEvents(ctx context.Context, tx sqlRunner, obs []observation, sources map[string]source, d discovery) ([]Event, error) {
	sessions := sessionPaths(sources)
	cwds := map[string]map[string]bool{}
	groupOrder := []string{}
	groups := map[string][]Event{}
	for _, o := range obs {
		e := o.Event
		s := sources[o.Path]
		attribution := str(e.Cwd)
		if attribution == "" && str(e.SessionID) != "" {
			sk := e.Agent + ":" + str(e.SessionID) + ":" + s.Workspace
			if _, ok := cwds[sk]; !ok {
				cwds[sk] = map[string]bool{}
				rows, err := tx.QueryContext(ctx, "SELECT DISTINCT o.cwd FROM observations o JOIN sources s ON s.path=o.path WHERE o.agent=? AND o.session=? AND o.cwd<>'' AND json_extract(s.state,'$.Workspace')=? LIMIT 2", e.Agent, str(e.SessionID), s.Workspace)
				if err != nil {
					return nil, err
				}
				for rows.Next() {
					var c string
					if err = rows.Scan(&c); err != nil {
						rows.Close()
						return nil, err
					}
					cwds[sk][c] = true
				}
				err = rows.Err()
				rows.Close()
				if err != nil {
					return nil, err
				}
			}
			if len(cwds[sk]) == 1 {
				for c := range cwds[sk] {
					attribution = c
				}
			}
			if e.Agent == "pi" && attribution == "" {
				parent, _ := ancestor(o.Path, sources, sessions)
				attribution = str(meta(sources[parent].Header["cwd"]))
			}
		}
		e.Project, e.MappedCwd = projectFor(attribution, s.Workspace, d.Repositories, d.PathMaps)
		workspace := s.Workspace
		if workspace == "" {
			// Native history reads were authorized by physical directory, not cwd.
			// Only a trusted inventory workspace may become its display group.
			workspace = trustedWorkspace(str(e.MappedCwd), d.Repositories)
			if workspace == "" {
				e.Project = ptr("native:" + e.Agent)
			} else {
				e.Project = ptr(workspace)
			}
		}
		e.SourcePath = sourceReadPath(s)
		e.Offset = o.Offset
		e.SourceWorkspace = ptr(s.Workspace)
		e.Provenance = []Provenance{{PhysicalAgent: s.Agent, SourceWorkspace: e.SourceWorkspace, Path: sourceReadPath(s), Offset: o.Offset, Aliases: s.Aliases, Project: e.Project, Cwd: e.Cwd, MappedCwd: e.MappedCwd, Stale: s.Stale}}
		if s.Stale {
			e.Warnings = append(e.Warnings, "stale-source")
		}
		if e.Agent == "pi" && str(e.EntryID) != "" && str(e.SessionID) != "" {
			root, missing := ancestor(o.Path, sources, sessions)
			e.LineageRoot = meta(sources[root].Header["id"])
			if e.PersistedTimestamp == nil {
				e.Warnings = append(e.Warnings, "dedupe-unverified")
			}
			if missing {
				e.LineageMissing = true
				e.Warnings = append(e.Warnings, "parent-session-inaccessible")
			}
		}
		if _, ok := groups[o.Key]; !ok {
			groupOrder = append(groupOrder, o.Key)
		}
		groups[o.Key] = append(groups[o.Key], e)
	}
	missing := func(vs []Event) bool {
		for _, e := range vs {
			if e.LineageMissing {
				return true
			}
		}
		return false
	}
	lineageIndex := map[string]string{}
	for _, k := range groupOrder {
		vs, ok := groups[k]
		if !ok || !strings.HasPrefix(k, "pi:") || missing(vs) {
			continue
		}
		sigs := []string{}
		targets := map[string]bool{}
		for _, e := range vs {
			if e.PersistedTimestamp != nil {
				sig := str(e.LineageRoot) + ":" + fingerprint(e)
				sigs = append(sigs, sig)
				if target := lineageIndex[sig]; target != "" {
					if _, ok := groups[target]; ok {
						targets[target] = true
					}
				}
			}
		}
		target := k
		if len(targets) == 1 {
			for t := range targets {
				target = t
			}
			groups[target] = append(groups[target], vs...)
			delete(groups, k)
		}
		for _, s := range sigs {
			lineageIndex[s] = target
		}
	}
	for _, k := range groupOrder {
		vs, ok := groups[k]
		if !ok || !strings.HasPrefix(k, "pi:") || !missing(vs) {
			continue
		}
		sigs := map[string]bool{}
		for _, e := range vs {
			if e.PersistedTimestamp != nil {
				sigs[fingerprint(e)] = true
			}
		}
		matches := []string{}
		for _, candidate := range groupOrder {
			cs, ok := groups[candidate]
			if !ok || candidate == k || !strings.HasPrefix(candidate, "pi:") || missing(cs) {
				continue
			}
			for _, e := range cs {
				if sigs[fingerprint(e)] {
					matches = append(matches, candidate)
					break
				}
			}
		}
		if len(matches) == 1 {
			target := matches[0]
			groups[target] = append(groups[target], vs...)
			delete(groups, k)
			for i := range groups[target] {
				groups[target][i].Warnings = append(groups[target][i].Warnings, "dedupe-copy-unverified")
			}
		}
	}
	ids := []string{}
	for k := range groups {
		ids = append(ids, k)
	}
	sort.Strings(ids)
	selected := []Event{}
	for _, k := range ids {
		vs := groups[k]
		chosen := vs[0]
		for _, e := range vs[1:] {
			if rankLess(chosen, e) {
				chosen = e
			}
		}
		chosen.EventID = k
		times := []string{}
		warnings := []string{}
		projects, usage, metadata := map[string]bool{}, map[string]bool{}, map[string]bool{}
		var attribution *Event
		for i := range vs {
			e := &vs[i]
			if e.Timestamp != nil {
				times = append(times, *e.Timestamp)
			}
			warnings = append(warnings, e.Warnings...)
			projects[str(e.Project)] = true
			if e.SourceWorkspace != nil && (attribution == nil || rankLess(*attribution, *e)) {
				attribution = e
			}
			if chosen.Agent == "claude" {
				usage[encode(map[string]any{"input": e.Tokens.Input, "cache_read": e.Tokens.CacheRead, "cache_write": e.Tokens.CacheWrite, "writes": e.Tokens.Writes})] = true
			} else {
				usage[encode(e.RawUsage)] = true
			}
			metadata[encode([]any{e.Provider, e.Model, e.Route, e.Tier})] = true
		}
		if len(times) > 0 {
			sort.Slice(times, func(i, j int) bool { a, _ := parseTime(times[i]); b, _ := parseTime(times[j]); return a.Before(b) })
			chosen.Timestamp = ptr(times[0])
		} else {
			chosen.Timestamp = nil
		}
		if len(projects) > 1 {
			warnings = append(warnings, "project-conflict")
		}
		if attribution != nil {
			chosen.Project, chosen.MappedCwd, chosen.Cwd, chosen.SourceWorkspace = attribution.Project, attribution.MappedCwd, attribution.Cwd, attribution.SourceWorkspace
		}
		if len(usage) > 1 {
			warnings = append(warnings, "snapshot-usage-conflict")
		}
		if len(metadata) > 1 {
			warnings = append(warnings, "snapshot-metadata-conflict")
		}
		if chosen.Agent == "claude" {
			ordered := append([]Event{}, vs...)
			sort.Slice(ordered, func(i, j int) bool {
				a, b := ordered[i], ordered[j]
				if str(a.PersistedTimestamp) != str(b.PersistedTimestamp) {
					return str(a.PersistedTimestamp) < str(b.PersistedTimestamp)
				}
				if a.SourcePath != b.SourcePath {
					return a.SourcePath < b.SourcePath
				}
				return a.Offset < b.Offset
			})
			for i := 1; i < len(ordered); i++ {
				if val(ordered[i].Tokens.Output) < val(ordered[i-1].Tokens.Output) {
					warnings = append(warnings, "snapshot-counter-decrease")
				}
			}
		}
		chosen.Warnings = unique(warnings)
		chosen.SnapshotCount = len(vs)
		chosen.Provenance = []Provenance{}
		chosen.Variants = []Variant{}
		for _, e := range vs {
			chosen.Provenance = append(chosen.Provenance, e.Provenance...)
			chosen.Variants = append(chosen.Variants, Variant{e.RawUsage, e.Tokens, e.Timestamp, e.Model, e.Provider})
		}
		selected = append(selected, chosen)
	}
	return selected, nil
}
func rankLess(a, b Event) bool {
	rank := func(e Event) []int64 {
		complete := int64(0)
		for _, n := range []*int64{e.Tokens.Input, e.Tokens.Output, e.Tokens.CacheRead, e.Tokens.CacheWrite} {
			if n != nil {
				complete++
			}
		}
		return []int64{complete, val(e.Tokens.Output)}
	}
	ar, br := rank(a), rank(b)
	for i := range ar {
		if ar[i] != br[i] {
			return ar[i] < br[i]
		}
	}
	contextTotal := func(e Event) *big.Int {
		sum := new(big.Int)
		for _, p := range []*int64{e.Tokens.Input, e.Tokens.CacheRead, e.Tokens.CacheWrite} {
			sum.Add(sum, big.NewInt(val(p)))
		}
		return sum
	}
	if cmp := contextTotal(a).Cmp(contextTotal(b)); cmp != 0 {
		return cmp < 0
	}
	if str(a.PersistedTimestamp) != str(b.PersistedTimestamp) {
		return str(a.PersistedTimestamp) < str(b.PersistedTimestamp)
	}
	if (a.SourceWorkspace != nil) != (b.SourceWorkspace != nil) {
		return a.SourceWorkspace == nil
	}
	if a.SourcePath != b.SourcePath {
		return a.SourcePath < b.SourcePath
	}
	return a.Offset < b.Offset
}
