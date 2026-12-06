package quota

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/config"
)

// PlanEraWindow is the resolved time window for one configured plan tier.
type PlanEraWindow struct {
	Plan  string
	Tier  string
	Since time.Time
	Until time.Time
}

// ApplyPlanEraFilter filters edges to either the requested tier's window or,
// by default, the latest configured tier for planID so calibration and
// regression never pool edges across plan-capacity upgrades. Returns nil window
// when allEras is true or no eras are configured for planID.
func ApplyPlanEraFilter(edges []*EdgeRecord, planID string, eras []config.PlanEra, requestedTier string, allEras bool) ([]*EdgeRecord, *PlanEraWindow, error) {
	if allEras || len(eras) == 0 || strings.TrimSpace(planID) == "" {
		return edges, nil, nil
	}
	normPlan := NormalizePlanID(planID)
	var matching []PlanEraWindow
	for _, e := range eras {
		if NormalizePlanID(e.Plan) != normPlan {
			continue
		}
		var since time.Time
		if strings.TrimSpace(e.Since) != "" {
			t, err := time.Parse(time.RFC3339, strings.TrimSpace(e.Since))
			if err != nil {
				return nil, nil, fmt.Errorf("plan_eras (%s/%s): invalid since %q: %w", e.Plan, e.Tier, e.Since, err)
			}
			since = t
		}
		matching = append(matching, PlanEraWindow{
			Plan:  normPlan,
			Tier:  strings.TrimSpace(e.Tier),
			Since: since,
		})
	}
	if len(matching) == 0 {
		if strings.TrimSpace(requestedTier) != "" {
			return nil, nil, fmt.Errorf("no plan_eras configured for %s", normPlan)
		}
		return edges, nil, nil
	}

	sort.Slice(matching, func(i, j int) bool {
		return matching[i].Since.Before(matching[j].Since)
	})
	for i := 0; i+1 < len(matching); i++ {
		matching[i].Until = matching[i+1].Since
	}

	selected := matching[len(matching)-1]
	if strings.TrimSpace(requestedTier) != "" {
		found := false
		for _, w := range matching {
			if strings.EqualFold(w.Tier, strings.TrimSpace(requestedTier)) {
				selected = w
				found = true
				break
			}
		}
		if !found {
			return nil, nil, fmt.Errorf("unknown tier %q for plan %s", requestedTier, normPlan)
		}
	}

	return FilterEdgesByWindow(edges, selected.Since, selected.Until), &selected, nil
}
