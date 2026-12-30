package spend

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	catalogSource "github.com/mschulkind-oss/bedrock-spend"
)

type Catalog struct {
	Revision  string `json:"revision"`
	CheckedOn string `json:"checked_on"`
	PerTokens int64  `json:"per_tokens"`
	Entries   []Rate `json:"entries"`
}
type Rate struct {
	Provider        string            `json:"provider"`
	Model           string            `json:"model"`
	Route           string            `json:"route"`
	Tier            string            `json:"tier"`
	EffectiveFrom   *string           `json:"effective_from"`
	EffectiveBefore *string           `json:"effective_before"`
	Input           string            `json:"input"`
	Output          string            `json:"output"`
	CacheRead       string            `json:"cache_read"`
	CacheWrite      map[string]string `json:"cache_write"`
	LongThreshold   *int64            `json:"long_context_threshold"`
	LongMultipliers map[string]string `json:"long_multipliers"`
	SourceURL       string            `json:"source_url"`
	Confidence      string            `json:"confidence"`
	CheckedOn       string            `json:"checked_on"`
	RouteConfidence string            `json:"route_confidence"`
	LongConfidence  string            `json:"long_context_confidence"`
	TimePrecision   string            `json:"effective_time_precision"`
	RateID          string            `json:"rate_id"`
}

func loadCatalog(b []byte) (Catalog, error) {
	if len(b) == 0 {
		b = catalogSource.Catalog
	}
	var c Catalog
	if err := json.Unmarshal(b, &c); err != nil {
		return c, fmt.Errorf("invalid catalog JSON")
	}
	n := c.PerTokens
	for n > 1 && n%10 == 0 {
		n /= 10
	}
	if n != 1 || len(c.Entries) == 0 || c.Revision == "" {
		return c, fmt.Errorf("invalid catalog denominator, revision or entries")
	}
	topChecked, hasTopChecked := parseEffectiveInstant(c.CheckedOn, true)
	if c.CheckedOn != "" && !hasTopChecked {
		return c, fmt.Errorf("invalid catalog checked_on")
	}
	for _, r := range c.Entries {
		ps := []string{r.Input, r.Output, r.CacheRead}
		for _, v := range r.CacheWrite {
			ps = append(ps, v)
		}
		for _, v := range r.LongMultipliers {
			ps = append(ps, v)
		}
		for _, s := range ps {
			v, err := decimal(s)
			if err != nil || v.Sign() < 0 {
				return c, fmt.Errorf("invalid catalog rate")
			}
		}
		if hasTopChecked {
			var entryChecked time.Time
			var hasEntryChecked bool
			if r.CheckedOn != "" {
				entryChecked, hasEntryChecked = parseEffectiveInstant(r.CheckedOn, true)
				if !hasEntryChecked {
					return c, fmt.Errorf("invalid entry checked_on")
				}
				if topChecked.Before(entryChecked) {
					return c, fmt.Errorf("catalog checked_on lags entry checked_on")
				}
			}
			if r.EffectiveFrom != nil && *r.EffectiveFrom != "" {
				effFrom, ok := parseEffectiveInstant(*r.EffectiveFrom, false)
				if !ok {
					return c, fmt.Errorf("invalid entry effective_from")
				}
				expired := false
				if r.EffectiveBefore != nil && *r.EffectiveBefore != "" {
					if effBefore, ok := parseEffectiveInstant(*r.EffectiveBefore, false); ok && !effBefore.After(topChecked) {
						expired = true
					}
				}
				isBedrock := r.Provider == "" || r.Provider == "amazon-bedrock" || r.Provider == "bedrock"
				activeWhenChecked := hasEntryChecked && !effFrom.After(entryChecked)
				if !expired && (isBedrock || activeWhenChecked) && topChecked.Before(effFrom) {
					return c, fmt.Errorf("catalog checked_on precedes active entry effective_from")
				}
			}
		}
	}
	return c, nil
}
func modelRoute(observed string, c Catalog) (string, string) {
	m := strings.TrimSuffix(observed, "[1m]")
	known := map[string]bool{}
	for _, r := range c.Entries {
		known[r.Model] = true
	}
	route := ""
	for _, p := range [][2]string{{"global.", "global"}, {"us.", "us_geo"}, {"in.", "in_geo"}} {
		if strings.HasPrefix(m, p[0]) && known[strings.TrimPrefix(m, p[0])] {
			m = strings.TrimPrefix(m, p[0])
			route = p[1]
			break
		}
	}
	if strings.HasPrefix(m, "claude-") {
		m = "anthropic." + m
	}
	return m, route
}
func boundary(s string) (string, error) {
	if s == "" {
		return "", nil
	}
	if len(s) == 10 {
		s += "T00:00:00Z"
	}
	t, err := parseTime(s)
	if err != nil {
		return "", fmt.Errorf("assumption boundary must be an aware ISO time or date")
	}
	return isoFormat(t), nil
}
func validateQuery(q ReportQuery) error {
	if q.Mode != "best_available" && q.Mode != "historical" && q.Mode != "as_of_current_rates" {
		return fmt.Errorf("unknown pricing mode")
	}
	for _, a := range q.Assumptions {
		for k, v := range a.Match {
			if k != "agent" && k != "project" && k != "model" && k != "provider" {
				return fmt.Errorf("unsupported assumption match field")
			}
			if len(v) > 4096 {
				return fmt.Errorf("assumption metadata too long")
			}
		}
		for k, v := range a.Values {
			if k != "provider" && k != "model" && k != "route" && k != "tier" {
				return fmt.Errorf("unsupported assumption value field")
			}
			if len(v) > 4096 {
				return fmt.Errorf("assumption metadata too long")
			}
		}
		start, err := boundary(a.From)
		if err != nil {
			return err
		}
		end, err := boundary(a.Before)
		if err != nil {
			return err
		}
		if start != "" && end != "" && start >= end {
			return fmt.Errorf("assumption interval must be nonempty")
		}
	}
	return nil
}
