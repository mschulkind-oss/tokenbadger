package ledger

import (
	"database/sql"
	"errors"
	"path"
	"strings"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
)

type launchRef struct{ harness, toolUseID string }

// mergeText is a commutative, idempotent merge of two nullable text values: known wins, then the smaller.
func mergeText(col string) string {
	return col + ` = CASE WHEN launches.` + col + ` IS NULL THEN excluded.` + col + ` WHEN excluded.` + col +
		` IS NULL THEN launches.` + col + ` ELSE min(launches.` + col + `, excluded.` + col + `) END`
}

var upsertLaunchQ = `INSERT INTO launches (harness, tool_use_id, parent_run_id, alias, agent_type, effort, at_ms, child_agent_id,
 resolved_model) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (harness, tool_use_id) DO UPDATE SET ` +
	mergeText("parent_run_id") + ", " + mergeText("alias") + ", " + mergeText("agent_type") + ", " + mergeText("effort") + ", " +
	mergeText("at_ms") + ", " + mergeText("child_agent_id") + ", " + mergeText("resolved_model")

func (a *applier) upsertLaunch(harness, toolUseID string, parent int64, alias, agentType, effort string, at nint, child, resolved string) error {
	_, err := a.exec(upsertLaunchQ, harness, toolUseID, parent, nullStr(alias), nullStr(agentType), nullStr(effort), at.arg(),
		nullStr(child), nullStr(resolved))
	return err
}

// putSidecar replaces the file's sidecar row and marks the runs named before and after for relinking.
func (a *applier) putSidecar(fileID int64, sc *event.Sidecar) error {
	row, err := a.queryRow(`SELECT harness, session_id, agent_id FROM sidecars WHERE file_id = ?`, fileID)
	if err != nil {
		return err
	}
	var h, sess, agent string
	if err := row.Scan(&h, &sess, &agent); err == nil {
		if err := a.markRun(h, sess, agent); err != nil {
			return err
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if _, err := a.exec(`INSERT INTO sidecars (file_id, harness, session_id, agent_id, tool_use_id, alias, agent_type, effort,
	  depth, requested_model, resolved_model) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	  ON CONFLICT (file_id) DO UPDATE SET harness = excluded.harness, session_id = excluded.session_id,
	  agent_id = excluded.agent_id, tool_use_id = excluded.tool_use_id, alias = excluded.alias,
	  agent_type = excluded.agent_type, effort = excluded.effort, depth = excluded.depth,
	  requested_model = excluded.requested_model, resolved_model = excluded.resolved_model`,
		fileID, string(sc.Harness), sc.Session, sc.Agent, nullStr(sc.ToolUseID), nullStr(sc.Alias), nullStr(sc.AgentType),
		nullStr(sc.Effort), fromPtr(sc.Depth).arg(), nullStr(sc.RequestedModel), nullStr(sc.ResolvedModel)); err != nil {
		return err
	}
	return a.markRun(string(sc.Harness), sc.Session, sc.Agent)
}

func (a *applier) markRun(harness, session, agent string) error {
	row, err := a.queryRow(`SELECT id FROM runs WHERE harness = ? AND session_id = ? AND agent_id = ?`, harness, session, agent)
	if err != nil {
		return err
	}
	var id int64
	if err := row.Scan(&id); err == nil {
		a.relink[id] = true
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	return nil
}

func (a *applier) markQuery(q string, args ...any) error {
	rs, err := a.tx.QueryContext(a.ctx, q, args...)
	if err != nil {
		return err
	}
	defer rs.Close()
	for rs.Next() {
		var id int64
		if err := rs.Scan(&id); err != nil {
			return err
		}
		a.relink[id] = true
	}
	return rs.Err()
}

// collectRelinks adds the children that this step's launches, new main runs or pi file can now resolve.
func (a *applier) collectRelinks(tools []launchRef, piFile bool, filePath string) error {
	for _, t := range tools {
		if err := a.markQuery(`SELECT r.id FROM launches l JOIN runs p ON p.id = l.parent_run_id
		  JOIN runs r ON r.harness = l.harness AND r.session_id = p.session_id AND r.agent_id = l.child_agent_id
		  WHERE l.harness = ? AND l.tool_use_id = ?`, t.harness, t.toolUseID); err != nil {
			return err
		}
		if err := a.markQuery(`SELECT r.id FROM sidecars s JOIN runs r ON r.harness = s.harness
		  AND r.session_id = s.session_id AND r.agent_id = s.agent_id WHERE s.harness = ? AND s.tool_use_id = ?`,
			t.harness, t.toolUseID); err != nil {
			return err
		}
	}
	for k, r := range a.runs {
		if r.created && k.Harness == event.Claude && k.Agent == "" {
			if err := a.markQuery(`SELECT id FROM runs WHERE harness = 'claude' AND session_id = ? AND agent_id != ''`, k.Session); err != nil {
				return err
			}
		}
	}
	if piFile {
		base := piRefTail(filePath)
		rs, err := a.tx.QueryContext(a.ctx, `SELECT id, parent_ref FROM runs WHERE harness = 'pi' AND parent_ref IS NOT NULL`)
		if err != nil {
			return err
		}
		defer rs.Close()
		for rs.Next() {
			var id int64
			var ref string
			if err := rs.Scan(&id, &ref); err != nil {
				return err
			}
			if piRefTail(ref) == base {
				a.relink[id] = true
			}
		}
		return rs.Err()
	}
	return nil
}

// linkage is a run's resolved parent and request fields.
type linkage struct {
	parent                        nint
	evidence, launch              string
	alias, agentType, effort, res string
	depth                         nint
	hasRequest                    bool
}

func (a *applier) relinkAll() error {
	for id := range a.relink {
		if err := a.relinkRun(id); err != nil {
			return err
		}
	}
	a.relink = map[int64]bool{}
	return nil
}

func (a *applier) relinkRun(id int64) error {
	row, err := a.queryRow(`SELECT harness, session_id, agent_id, role, coalesce(parent_ref, ''), parent_run_id,
	  coalesce(link_evidence, ''), coalesce(launch_tool_use_id, ''), coalesce(requested_alias, ''), coalesce(agent_type, ''),
	  coalesce(requested_effort, ''), coalesce(resolved_model, ''), depth, has_request FROM runs WHERE id = ?`, id)
	if err != nil {
		return err
	}
	var h, sess, agent, role, ref string
	var old linkage
	var parent, depth sql.NullInt64
	if err := row.Scan(&h, &sess, &agent, &role, &ref, &parent, &old.evidence, &old.launch, &old.alias, &old.agentType,
		&old.effort, &old.res, &depth, &old.hasRequest); err != nil {
		return err
	}
	old.parent, old.depth = fromNull(parent), fromNull(depth)
	var nl linkage
	switch {
	case h == string(event.Claude) && agent != "" && agent != UnlinkedWorkerAgent:
		nl, err = a.claudeLink(id, sess, agent)
	case h == string(event.Pi) && ref != "":
		nl, err = a.piLink(id, ref)
	}
	if err != nil {
		return err
	}
	if nl == old {
		return nil
	}
	_, err = a.exec(`UPDATE runs SET parent_run_id = ?, link_evidence = ?, launch_tool_use_id = ?, requested_alias = ?,
	  agent_type = ?, requested_effort = ?, resolved_model = ?, depth = ?, has_request = ? WHERE id = ?`,
		nl.parent.arg(), nullStr(nl.evidence), nullStr(nl.launch), nullStr(nl.alias), nullStr(nl.agentType),
		nullStr(nl.effort), nullStr(nl.res), nl.depth.arg(), b2i(nl.hasRequest), id)
	return err
}

type launchRow struct {
	tool                               string
	parent                             int64
	alias, agentType, effort, resolved string
}

const launchCols = `l.tool_use_id, l.parent_run_id, coalesce(l.alias, ''), coalesce(l.agent_type, ''),
 coalesce(l.effort, ''), coalesce(l.resolved_model, '')`

func scanLaunch(row *sql.Row) (*launchRow, error) {
	var l launchRow
	err := row.Scan(&l.tool, &l.parent, &l.alias, &l.agentType, &l.effort, &l.resolved)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &l, nil
}

func firstOf(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// claudeLink applies §5: launch record, else the session's main run by path, else unlinked.
func (a *applier) claudeLink(id int64, session, agent string) (linkage, error) {
	var nl linkage
	row, err := a.queryRow(`SELECT coalesce(tool_use_id, ''), coalesce(alias, ''), coalesce(agent_type, ''),
	  coalesce(effort, ''), depth FROM sidecars WHERE harness = 'claude' AND session_id = ? AND agent_id = ?
	  ORDER BY tool_use_id, alias, agent_type, effort, depth LIMIT 1`, session, agent)
	if err != nil {
		return nl, err
	}
	var sc struct{ tool, alias, agentType, effort string }
	var depth sql.NullInt64
	hasSidecar := true
	if err := row.Scan(&sc.tool, &sc.alias, &sc.agentType, &sc.effort, &depth); errors.Is(err, sql.ErrNoRows) {
		hasSidecar = false
	} else if err != nil {
		return nl, err
	}
	var l *launchRow
	if hasSidecar && sc.tool != "" {
		if row, err = a.queryRow(`SELECT `+launchCols+` FROM launches l WHERE l.harness = 'claude' AND l.tool_use_id = ?
		  AND l.parent_run_id IS NOT NULL`, sc.tool); err != nil {
			return nl, err
		}
		if l, err = scanLaunch(row); err != nil {
			return nl, err
		}
	}
	if l == nil {
		if row, err = a.queryRow(`SELECT `+launchCols+` FROM launches l JOIN runs p ON p.id = l.parent_run_id
		  WHERE l.harness = 'claude' AND l.child_agent_id = ? AND p.session_id = ? ORDER BY l.tool_use_id LIMIT 1`,
			agent, session); err != nil {
			return nl, err
		}
		if l, err = scanLaunch(row); err != nil {
			return nl, err
		}
	}
	if l != nil && l.parent != id {
		nl.parent, nl.evidence = some(l.parent), "launch-record"
	} else {
		row, err := a.queryRow(`SELECT id FROM runs WHERE harness = 'claude' AND session_id = ? AND agent_id = ''`, session)
		if err != nil {
			return nl, err
		}
		var main int64
		if err := row.Scan(&main); err == nil {
			nl.parent, nl.evidence = some(main), "path"
		} else if !errors.Is(err, sql.ErrNoRows) {
			return nl, err
		}
	}
	if l != nil {
		nl.launch, nl.alias, nl.agentType, nl.effort, nl.res = l.tool, l.alias, l.agentType, l.effort, l.resolved
	}
	if hasSidecar {
		nl.launch = firstOf(nl.launch, sc.tool)
		nl.alias, nl.agentType, nl.effort = firstOf(nl.alias, sc.alias), firstOf(nl.agentType, sc.agentType), firstOf(nl.effort, sc.effort)
		nl.depth = fromNull(depth)
	}
	nl.hasRequest = l != nil || hasSidecar
	return nl, nil
}

// piRefTail is the part of a pi session path a recorded parent is matched by: the base name, or for a
// subagent run's session.jsonl the four components from the parent session's directory down.
func piRefTail(p string) string {
	if path.Base(p) != piRunSession {
		return path.Base(p)
	}
	parts := strings.Split(p, "/")
	if len(parts) < 4 {
		return path.Base(p)
	}
	return strings.Join(parts[len(parts)-4:], "/")
}

const piRunSession = "session.jsonl"

// piLink links to the main run of the one read pi session file whose path ends with the recorded parent's tail.
func (a *applier) piLink(id int64, ref string) (linkage, error) {
	var nl linkage
	base := piRefTail(ref)
	if base == "/" || base == "." {
		return nl, nil
	}
	rs, err := a.tx.QueryContext(a.ctx, `SELECT r.id FROM files f JOIN runs r ON r.harness = 'pi'
	  AND r.session_id = f.session_id AND r.agent_id = '' WHERE f.harness = 'pi' AND f.kind = 'transcript'
	  AND f.session_id != '' AND (f.path = ?1 OR substr(f.path, -length(?1) - 1) = '/' || ?1)`, base)
	if err != nil {
		return nl, err
	}
	defer rs.Close()
	var matches []int64
	for rs.Next() {
		var m int64
		if err := rs.Scan(&m); err != nil {
			return nl, err
		}
		matches = append(matches, m)
	}
	if err := rs.Err(); err != nil {
		return nl, err
	}
	if len(matches) == 1 && matches[0] != id {
		nl.parent, nl.evidence = some(matches[0]), "session-header"
	}
	return nl, nil
}
