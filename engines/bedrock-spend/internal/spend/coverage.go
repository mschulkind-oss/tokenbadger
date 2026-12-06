package spend

func activeSource(path string, d discovery) bool {
	return within(path, append(append([]string{}, d.SourceRoots...), d.Repositories...))
}
func incompleteDiscovery(d discovery) bool {
	for _, list := range [][]Diagnostic{d.Warnings, d.MetadataWarnings} {
		for _, w := range list {
			if failureCode(w.Code) {
				return true
			}
		}
	}
	return false
}
func scopedDiagnostics(d discovery) []Diagnostic {
	return safeDiagnostics(scopedDiagnosticDetails(d))
}

func scopedDiagnosticDetails(d discovery) []Diagnostic {
	result := []Diagnostic{}
	for _, w := range d.Warnings {
		if w.Path == "" || w.Path == "(discovery)" || activeSource(w.Path, d) {
			result = append(result, w)
		}
	}
	return result
}
