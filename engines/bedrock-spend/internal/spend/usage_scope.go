package spend

func hasUsageScope(q UsageQuery) bool {
	for _, root := range q.WorkspaceRoots {
		if root != "" {
			return true
		}
	}
	for _, roots := range q.NativeRoots {
		for _, root := range roots {
			if root != "" {
				return true
			}
		}
	}
	return false
}

func trustedWorkspace(cwd string, roots []string) string {
	workspace := ""
	for _, r := range roots {
		if within(cwd, []string{r}) && len(r) > len(workspace) {
			workspace = r
		}
	}
	return workspace
}

// usageScopeMatches uses only saved, engine-authored source provenance. Payload
// cwd/project fields are attribution hints, never source authorization. expand is
// lexical (Abs/Clean), unlike canonical; cached queries perform no producer IO.
func usageScopeMatches(ev Event, q UsageQuery) bool {
	if !q.ScopeRestricted && len(q.WorkspaceRoots) == 0 && len(q.NativeRoots) == 0 {
		return true
	}
	workspaces := make([]string, 0, len(q.WorkspaceRoots))
	for _, r := range q.WorkspaceRoots {
		if r != "" {
			workspaces = append(workspaces, expand(r))
		}
	}
	if str(ev.SourceWorkspace) != "" && within(str(ev.SourceWorkspace), workspaces) {
		return true
	}
	roots := []string{}
	for _, r := range q.NativeRoots[ev.Agent] {
		if r != "" {
			roots = append(roots, expand(r))
		}
	}
	if len(ev.Provenance) == 0 && within(ev.SourcePath, roots) {
		return true
	}
	for _, p := range ev.Provenance {
		physicalAgent := p.PhysicalAgent
		if physicalAgent == "" {
			physicalAgent = ev.Agent
		}
		roots = nil
		for _, r := range q.NativeRoots[physicalAgent] {
			if r != "" {
				roots = append(roots, expand(r))
			}
		}
		if str(p.SourceWorkspace) != "" && within(str(p.SourceWorkspace), workspaces) {
			return true
		}
		if within(p.Path, roots) {
			return true
		}
		for _, alias := range p.Aliases {
			if within(alias, roots) {
				return true
			}
		}
	}
	return false
}
