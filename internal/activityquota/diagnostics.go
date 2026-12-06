package activityquota

import "regexp"

const maxDiagnosticCodes = 128

var diagnosticCode = regexp.MustCompile(`^[a-z0-9][a-z0-9_.:-]{0,79}$`)

func diagnosticCountLimit() int {
	return int(min(int64(^uint(0)>>1), int64(1<<53-1)))
}

// Aggregate repeated codes rather than retained line contents. Overflow codes
// are counted together; both serialized size and browser-safe counts stay bounded.
func boundedDiagnostics(ds []Diagnostic) ([]Diagnostic, bool) {
	out := make([]Diagnostic, 0, min(len(ds), maxDiagnosticCodes))
	indices := map[string]int{}
	truncated := false
	limit := diagnosticCountLimit()
	for _, d := range ds {
		code := d.Code
		if !diagnosticCode.MatchString(code) {
			code = "diagnostics-limit"
			truncated = true
		}
		if _, ok := indices[code]; !ok && len(out) >= maxDiagnosticCodes-1 {
			code = "diagnostics-limit"
			truncated = true
		}
		count := d.Count
		if count < 0 {
			count = 0
			truncated = true
		}
		if count > limit {
			count = limit
			truncated = true
		}
		index, exists := indices[code]
		if !exists {
			index = len(out)
			indices[code] = index
			out = append(out, Diagnostic{Code: code})
		}
		if count > limit-out[index].Count {
			out[index].Count = limit
			truncated = true
		} else {
			out[index].Count += count
		}
	}
	return out, truncated
}
