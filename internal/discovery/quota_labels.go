package discovery

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	maxQuotaLabels   = 32
	maxQuotaLabelKey = 96
	maxQuotaLabelLen = 64
)

// ValidateQuotaLabels checks the optional quota window label overrides.
func (p Profile) ValidateQuotaLabels() error {
	if len(p.QuotaLabels) > maxQuotaLabels {
		return fmt.Errorf("quotaLabels has more than %d entries", maxQuotaLabels)
	}
	for k, v := range p.QuotaLabels {
		if k == "" || len(k) > maxQuotaLabelKey || !utf8.ValidString(k) {
			return fmt.Errorf("quotaLabels key %q must be a window id of 1 to %d bytes", k, maxQuotaLabelKey)
		}
		t := strings.TrimSpace(v)
		if n := utf8.RuneCountInString(t); n < 1 || n > maxQuotaLabelLen || !utf8.ValidString(t) || strings.ContainsFunc(t, unicode.IsControl) {
			return fmt.Errorf("quotaLabels label for %q must be 1 to %d characters with no control characters", k, maxQuotaLabelLen)
		}
	}
	return nil
}
