package quota

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// PlanEra records a subscription tier transition in <db_dir>/plan_eras.jsonl
// so calibration and regression never pool edges across different quota caps.
type PlanEra struct {
	Plan  string `json:"plan"`
	Tier  string `json:"tier"`
	Since string `json:"since,omitempty"`
	Note  string `json:"note,omitempty"`
}

// PlanEraWindow is the resolved time window for one recorded plan tier.
type PlanEraWindow struct {
	Plan  string
	Tier  string
	Since time.Time
	Until time.Time
}

// PlanErasPath returns the append-only tier-transition ledger path under dbDir.
func PlanErasPath(dbDir string) string {
	return filepath.Join(dbDir, "plan_eras.jsonl")
}

// ReadPlanEras reads all recorded tier transitions from <db_dir>/plan_eras.jsonl.
// A missing file is not an error and returns nil, nil.
func ReadPlanEras(dbDir string) ([]PlanEra, error) {
	if strings.TrimSpace(dbDir) == "" {
		return nil, nil
	}
	f, err := os.Open(PlanErasPath(dbDir))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var eras []PlanEra
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var e PlanEra
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			return nil, fmt.Errorf("parse %s: %w", PlanErasPath(dbDir), err)
		}
		eras = append(eras, e)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return eras, nil
}

// AppendPlanEra validates and appends one tier transition to <db_dir>/plan_eras.jsonl.
func AppendPlanEra(dbDir string, era PlanEra) error {
	era.Plan = NormalizePlanID(strings.TrimSpace(era.Plan))
	era.Tier = strings.TrimSpace(era.Tier)
	era.Since = strings.TrimSpace(era.Since)
	era.Note = strings.TrimSpace(era.Note)
	if era.Plan == "" {
		return fmt.Errorf("plan is required")
	}
	if era.Tier == "" {
		return fmt.Errorf("tier is required")
	}
	if era.Since == "" {
		era.Since = time.Now().UTC().Format(time.RFC3339)
	} else if _, err := time.Parse(time.RFC3339, era.Since); err != nil {
		return fmt.Errorf("invalid since %q (want RFC3339): %w", era.Since, err)
	}
	if err := os.MkdirAll(dbDir, 0o755); err != nil {
		return err
	}
	line, err := json.Marshal(era)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(PlanErasPath(dbDir), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(line, '\n'))
	return err
}

// NormalizeObservedTier maps a prober's PlanType string to a canonical tier
// name for plan_eras.jsonl, returning "" for generic/unknown labels (such as
// bare "Antigravity") so fallback strings never trigger spurious era transitions.
func NormalizeObservedTier(planID, planType string) string {
	normPlan := NormalizePlanID(planID)
	raw := strings.TrimSpace(planType)
	if raw == "" {
		return ""
	}
	lower := strings.ToLower(raw)
	if normPlan == "antigravity" {
		switch lower {
		case "antigravity":
			return ""
		case "ultra 5x", "ai-ultra-5x", "g1-ultra-lite-tier":
			return "ai-ultra-5x"
		case "ultra 20x", "ai-ultra-20x", "g1-ultra-tier":
			return "ai-ultra-20x"
		case "ai pro", "google ai pro", "pro", "ai-pro":
			return "ai-pro"
		}
	}
	return lower
}

// RecordObservedTierIfChanged appends a new era to <dbDir>/plan_eras.jsonl
// when snap reports a concrete tier that differs from the latest recorded tier
// for planID.
func RecordObservedTierIfChanged(dbDir, planID, planType string, at time.Time) (bool, error) {
	tier := NormalizeObservedTier(planID, planType)
	if tier == "" || strings.TrimSpace(dbDir) == "" {
		return false, nil
	}
	eras, err := ReadPlanEras(dbDir)
	if err != nil {
		return false, err
	}
	normPlan := NormalizePlanID(planID)
	var latestSince time.Time
	var latestTier string
	var hasLatest bool
	for _, e := range eras {
		if NormalizePlanID(e.Plan) != normPlan {
			continue
		}
		var since time.Time
		if strings.TrimSpace(e.Since) != "" {
			t, err := time.Parse(time.RFC3339, strings.TrimSpace(e.Since))
			if err != nil {
				continue
			}
			since = t
		}
		if !hasLatest || !since.Before(latestSince) {
			latestSince = since
			latestTier = strings.TrimSpace(e.Tier)
			hasLatest = true
		}
	}
	if hasLatest && strings.EqualFold(latestTier, tier) {
		return false, nil
	}
	if at.IsZero() {
		at = time.Now().UTC()
	}
	return true, AppendPlanEra(dbDir, PlanEra{
		Plan:  normPlan,
		Tier:  tier,
		Since: at.UTC().Format(time.RFC3339),
		Note:  "auto-detected from prober",
	})
}

// ApplyPlanEraFilter filters edges to either the requested tier's window or,
// by default, the latest recorded tier for planID so calibration and
// regression never pool edges across plan-capacity upgrades. Returns nil window
// when allEras is true or no eras are recorded for planID.
func ApplyPlanEraFilter(edges []*EdgeRecord, planID string, eras []PlanEra, requestedTier string, allEras bool) ([]*EdgeRecord, *PlanEraWindow, error) {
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
			return nil, nil, fmt.Errorf("no plan_eras recorded for %s", normPlan)
		}
		return edges, nil, nil
	}

	sort.SliceStable(matching, func(i, j int) bool {
		return matching[i].Since.Before(matching[j].Since)
	})
	for i := 0; i+1 < len(matching); i++ {
		matching[i].Until = matching[i+1].Since
	}

	selected := matching[len(matching)-1]
	if req := strings.TrimSpace(requestedTier); req != "" {
		normReq := NormalizeObservedTier(normPlan, req)
		found := false
		for i := len(matching) - 1; i >= 0; i-- {
			w := matching[i]
			wNorm := NormalizeObservedTier(normPlan, w.Tier)
			if strings.EqualFold(w.Tier, req) || (normReq != "" && (strings.EqualFold(w.Tier, normReq) || (wNorm != "" && strings.EqualFold(wNorm, normReq)))) {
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
