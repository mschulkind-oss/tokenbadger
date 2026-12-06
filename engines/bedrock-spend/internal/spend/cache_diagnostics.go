package spend

import (
	"sort"
	"strings"
)

func safeDiagnostics(in []Diagnostic) []Diagnostic {
	codes := map[string]int64{}
	for _, d := range in {
		if len(d.Code) <= 96 && safeDiagnosticCode(d.Code) {
			n := max(int64(1), d.Count)
			if sum, err := checkedAdd(codes[d.Code], n); err == nil {
				codes[d.Code] = min(sum, int64(9007199254740991))
			} else {
				codes[d.Code] = 9007199254740991
			}
		}
	}
	names := []string{}
	for code := range codes {
		names = append(names, code)
	}
	sort.Strings(names)
	out := []Diagnostic{}
	for _, code := range names {
		if len(out) == 128 {
			break
		}
		out = append(out, Diagnostic{Code: code, Count: codes[code]})
	}
	return out
}
func safeDiagnosticCode(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z') && c != '-' && !(c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}
func failureCode(code string) bool {
	return strings.Contains(code, "unreadable") || strings.Contains(code, "source-changed") || strings.Contains(code, "stale-source") || code == "discovery-incomplete" || code == "missing-root" || code == "update-failed"
}
