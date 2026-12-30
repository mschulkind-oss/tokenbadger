package ledger

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// VerdictValue is the three-level human outcome scale (RULING-3, OQ-PM4).
type VerdictValue string

const (
	VerdictKeep    VerdictValue = "keep"
	VerdictRedo    VerdictValue = "redo"
	VerdictDiscard VerdictValue = "discard"

	VerdictSourceHuman  = "human"
	DefaultVerdictScale = "v1"
)

var (
	ErrInvalidVerdict       = errors.New("verdict-invalid-value")
	ErrInvalidVerdictSource = errors.New("verdict-invalid-source")
	ErrMissingVerdictTarget = errors.New("verdict-missing-target")
	ErrInvalidVerdictTag    = errors.New("verdict-invalid-tag")
)

// Verdict is a recorded human quality verdict for a session or workflow run.
type Verdict struct {
	VerdictID    string            `json:"verdict_id"`
	SessionID    string            `json:"session_id,omitempty"`
	RunID        string            `json:"run_id,omitempty"`
	Value        VerdictValue      `json:"value"`
	Source       string            `json:"source"`
	RecordedAt   time.Time         `json:"recorded_at"`
	ScaleVersion string            `json:"scale_version"`
	Note         string            `json:"note,omitempty"`
	Tags         map[string]string `json:"tags,omitempty"`
}

// VerdictFilter filters ListVerdicts queries.
type VerdictFilter struct {
	SessionID string
	RunID     string
	Value     VerdictValue
	Tags      map[string]string
	Limit     int
}

// KeptOutcomeFilter scopes CostPerKeptOutcome queries.
type KeptOutcomeFilter struct {
	Workspace string
	SessionID string
	Tags      map[string]string
}

// PricingCoverage reports how much of the workload in scope has a known price.
type PricingCoverage struct {
	TotalResponses    int64   `json:"total_responses"`
	PricedResponses   int64   `json:"priced_responses"`
	UnpricedResponses int64   `json:"unpriced_responses"`
	Ratio             float64 `json:"ratio"`
}

// VerdictCoverage reports how many work units in scope have an explicit human verdict.
// UnratedUnits are missing verdicts and are never coalesced to discard.
type VerdictCoverage struct {
	TotalUnits   int64   `json:"total_units"`
	RatedUnits   int64   `json:"rated_units"`
	UnratedUnits int64   `json:"unrated_units"`
	KeepCount    int64   `json:"keep_count"`
	RedoCount    int64   `json:"redo_count"`
	DiscardCount int64   `json:"discard_count"`
	Ratio        float64 `json:"ratio"`
}

// KeptOutcomeCost is the ratio sum_known / count(verdict == keep) with two-sided coverage.
type KeptOutcomeCost struct {
	SumKnownUSD     float64         `json:"sum_known_usd"`
	SumKnownPico    int64           `json:"sum_known_pico"`
	KeptCount       int64           `json:"kept_count"`
	CostPerKeptUSD  *float64        `json:"cost_per_kept_usd"`
	PricingCoverage PricingCoverage `json:"pricing_coverage"`
	VerdictCoverage VerdictCoverage `json:"verdict_coverage"`
}

// Valid reports whether v is one of keep, redo, or discard.
func (v VerdictValue) Valid() bool {
	return v == VerdictKeep || v == VerdictRedo || v == VerdictDiscard
}

func newVerdictID(now time.Time) string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("vrd_%d_%s", now.UTC().UnixNano(), hex.EncodeToString(b[:]))
}

func normalizeVerdictTags(raw map[string]string) (map[string]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	out := make(map[string]string, len(raw))
	for k, v := range raw {
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if k == "" || v == "" {
			return nil, ErrInvalidVerdictTag
		}
		if prev, dup := out[k]; dup && prev != v {
			return nil, ErrInvalidVerdictTag
		}
		out[k] = v
	}
	return out, nil
}

func sortedTagKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func hasVerdictTagsTable(ctx context.Context, db *sql.DB) (bool, error) {
	var ok int
	err := db.QueryRowContext(ctx, `SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = 'verdict_tags'`).Scan(&ok)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func normalizeVerdict(v Verdict) (Verdict, error) {
	if !v.Value.Valid() {
		return Verdict{}, ErrInvalidVerdict
	}
	v.Source = strings.TrimSpace(v.Source)
	if v.Source == "" {
		v.Source = VerdictSourceHuman
	} else if v.Source != VerdictSourceHuman {
		return Verdict{}, ErrInvalidVerdictSource
	}
	v.SessionID = strings.TrimSpace(v.SessionID)
	v.RunID = strings.TrimSpace(v.RunID)
	if v.SessionID == "" && v.RunID == "" {
		return Verdict{}, ErrMissingVerdictTarget
	}
	tags, err := normalizeVerdictTags(v.Tags)
	if err != nil {
		return Verdict{}, err
	}
	v.Tags = tags
	if v.RecordedAt.IsZero() {
		v.RecordedAt = time.Now().UTC()
	} else {
		v.RecordedAt = v.RecordedAt.UTC()
	}
	v.ScaleVersion = strings.TrimSpace(v.ScaleVersion)
	if v.ScaleVersion == "" {
		v.ScaleVersion = DefaultVerdictScale
	}
	v.VerdictID = strings.TrimSpace(v.VerdictID)
	if v.VerdictID == "" {
		v.VerdictID = newVerdictID(v.RecordedAt)
	}
	v.Note = strings.TrimSpace(v.Note)
	return v, nil
}

const verdictTimestampLayout = "2006-01-02T15:04:05.000000000Z"

func insertVerdictTx(ctx context.Context, tx *sql.Tx, v Verdict) error {
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO verdicts (verdict_id, session_id, run_id, value, source, recorded_at, scale_version, note)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		v.VerdictID, v.SessionID, v.RunID, string(v.Value), v.Source,
		v.RecordedAt.UTC().Format(verdictTimestampLayout), v.ScaleVersion, v.Note,
	); err != nil {
		return err
	}
	for _, k := range sortedTagKeys(v.Tags) {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO verdict_tags (verdict_id, key, value) VALUES (?, ?, ?)`,
			v.VerdictID, k, v.Tags[k],
		); err != nil {
			return err
		}
	}
	return nil
}

// ParseVerdictsJSONL decodes newline-delimited JSON verdict records, skipping blank lines.
func ParseVerdictsJSONL(r io.Reader) ([]Verdict, error) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	out := []Verdict{}
	lineNum := 0
	for scanner.Scan() {
		lineNum++
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var v Verdict
		if err := json.Unmarshal(line, &v); err != nil {
			return nil, fmt.Errorf("line %d: %w", lineNum, err)
		}
		out = append(out, v)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// RecordVerdict validates and persists a human-recorded verdict in the ledger.
func (s *Store) RecordVerdict(ctx context.Context, v Verdict) (Verdict, error) {
	v, err := normalizeVerdict(v)
	if err != nil {
		return Verdict{}, err
	}
	err = s.write(ctx, func(tx *sql.Tx) (bool, error) {
		if err := insertVerdictTx(ctx, tx, v); err != nil {
			return false, err
		}
		_, err := bumpGeneration(ctx, tx)
		return true, err
	})
	if err != nil {
		return Verdict{}, err
	}
	return v, nil
}

// RecordVerdicts validates and persists a batch of human-recorded verdicts in a single transaction.
func (s *Store) RecordVerdicts(ctx context.Context, verdicts []Verdict) ([]Verdict, error) {
	if len(verdicts) == 0 {
		return []Verdict{}, nil
	}
	out := make([]Verdict, len(verdicts))
	for i, v := range verdicts {
		norm, err := normalizeVerdict(v)
		if err != nil {
			return nil, fmt.Errorf("verdict %d: %w", i, err)
		}
		out[i] = norm
	}
	err := s.write(ctx, func(tx *sql.Tx) (bool, error) {
		for _, v := range out {
			if err := insertVerdictTx(ctx, tx, v); err != nil {
				return false, err
			}
		}
		_, err := bumpGeneration(ctx, tx)
		return true, err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ListVerdicts returns recorded verdicts matching the filter, newest first.
func (s *Store) ListVerdicts(ctx context.Context, f VerdictFilter) ([]Verdict, error) {
	return listVerdicts(ctx, s.db, f)
}

// ListVerdicts returns recorded verdicts matching the filter, newest first.
func (r *Reader) ListVerdicts(ctx context.Context, f VerdictFilter) ([]Verdict, error) {
	return listVerdicts(ctx, r.db, f)
}

func listVerdicts(ctx context.Context, db *sql.DB, f VerdictFilter) ([]Verdict, error) {
	if f.Value != "" && !f.Value.Valid() {
		return nil, ErrInvalidVerdict
	}
	filterTags, err := normalizeVerdictTags(f.Tags)
	if err != nil {
		return nil, err
	}
	var hasTagsTable bool
	var checkedTagsTable bool
	if len(filterTags) > 0 {
		hasTagsTable, err = hasVerdictTagsTable(ctx, db)
		if err != nil {
			return nil, err
		}
		checkedTagsTable = true
		if !hasTagsTable {
			return []Verdict{}, nil
		}
	}

	var where []string
	var args []any
	if s := strings.TrimSpace(f.SessionID); s != "" {
		where = append(where, `session_id = ?`)
		args = append(args, s)
	}
	if r := strings.TrimSpace(f.RunID); r != "" {
		where = append(where, `run_id = ?`)
		args = append(args, r)
	}
	if f.Value != "" {
		where = append(where, `value = ?`)
		args = append(args, string(f.Value))
	}
	for _, k := range sortedTagKeys(filterTags) {
		where = append(where, `EXISTS (SELECT 1 FROM verdict_tags vt WHERE vt.verdict_id = verdicts.verdict_id AND vt.key = ? AND vt.value = ?)`)
		args = append(args, k, filterTags[k])
	}
	q := `SELECT verdict_id, session_id, run_id, value, source, recorded_at, scale_version, note FROM verdicts`
	if len(where) > 0 {
		q += ` WHERE ` + strings.Join(where, ` AND `)
	}
	q += ` ORDER BY recorded_at DESC, rowid DESC`
	if f.Limit > 0 {
		q += ` LIMIT ?`
		args = append(args, f.Limit)
	}
	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []Verdict{}
	idxByID := map[string]int{}
	for rows.Next() {
		var v Verdict
		var valStr, recStr string
		if err := rows.Scan(&v.VerdictID, &v.SessionID, &v.RunID, &valStr, &v.Source, &recStr, &v.ScaleVersion, &v.Note); err != nil {
			return nil, err
		}
		v.Value = VerdictValue(valStr)
		t, err := time.Parse(time.RFC3339Nano, recStr)
		if err != nil {
			return nil, fmt.Errorf("parse verdict recorded_at %q: %w", recStr, err)
		}
		v.RecordedAt = t.UTC()
		idxByID[v.VerdictID] = len(out)
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Sort chronologically in Go so legacy rows stored with RFC3339Nano
	// (omitting ".000000000" on whole seconds) still sort accurately.
	slices.SortStableFunc(out, func(a, b Verdict) int {
		return b.RecordedAt.Compare(a.RecordedAt)
	})
	for i := range out {
		idxByID[out[i].VerdictID] = i
	}
	if len(out) == 0 {
		return out, nil
	}
	if !checkedTagsTable {
		hasTagsTable, err = hasVerdictTagsTable(ctx, db)
		if err != nil {
			return nil, err
		}
	}
	if !hasTagsTable {
		return out, nil
	}
	if err := loadVerdictTags(ctx, db, out, idxByID); err != nil {
		return nil, err
	}
	return out, nil
}

func loadVerdictTags(ctx context.Context, db *sql.DB, verdicts []Verdict, idxByID map[string]int) error {
	const chunkSize = 500
	for start := 0; start < len(verdicts); start += chunkSize {
		end := start + chunkSize
		if end > len(verdicts) {
			end = len(verdicts)
		}
		placeholders := make([]string, end-start)
		args := make([]any, end-start)
		for i, v := range verdicts[start:end] {
			placeholders[i] = "?"
			args[i] = v.VerdictID
		}
		q := `SELECT verdict_id, key, value FROM verdict_tags WHERE verdict_id IN (` + strings.Join(placeholders, ",") + `) ORDER BY verdict_id, key`
		rows, err := db.QueryContext(ctx, q, args...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var vid, k, val string
			if err := rows.Scan(&vid, &k, &val); err != nil {
				rows.Close()
				return err
			}
			idx, ok := idxByID[vid]
			if !ok {
				continue
			}
			if verdicts[idx].Tags == nil {
				verdicts[idx].Tags = map[string]string{}
			}
			verdicts[idx].Tags[k] = val
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
	}
	return nil
}

// CostPerKeptOutcome computes sum_known(priced_workload) / count(verdict == keep)
// with two-sided coverage (pricing coverage + verdict coverage).
// Missing verdicts are never coalesced to discard and never inferred from behavior.
func (s *Store) CostPerKeptOutcome(ctx context.Context, f KeptOutcomeFilter) (KeptOutcomeCost, error) {
	return costPerKeptOutcome(ctx, s.db, f)
}

// CostPerKeptOutcome computes sum_known(priced_workload) / count(verdict == keep)
// with two-sided coverage (pricing coverage + verdict coverage).
// Missing verdicts are never coalesced to discard and never inferred from behavior.
func (r *Reader) CostPerKeptOutcome(ctx context.Context, f KeptOutcomeFilter) (KeptOutcomeCost, error) {
	return costPerKeptOutcome(ctx, r.db, f)
}

func costPerKeptOutcome(ctx context.Context, db *sql.DB, f KeptOutcomeFilter) (KeptOutcomeCost, error) {
	filterTags, err := normalizeVerdictTags(f.Tags)
	if err != nil {
		return KeptOutcomeCost{}, err
	}

	var verdicts []Verdict
	var matchedSessionVerdict map[string]VerdictValue
	var matchedRunVerdict map[string]VerdictValue
	if len(filterTags) > 0 {
		verdicts, err = listVerdicts(ctx, db, VerdictFilter{Tags: filterTags})
		if err != nil {
			return KeptOutcomeCost{}, err
		}
		matchedSessionVerdict = make(map[string]VerdictValue, len(verdicts))
		matchedRunVerdict = make(map[string]VerdictValue, len(verdicts))
		for _, v := range verdicts {
			if v.SessionID != "" {
				if _, exists := matchedSessionVerdict[v.SessionID]; !exists {
					matchedSessionVerdict[v.SessionID] = v.Value
				}
			}
			if v.RunID != "" {
				if _, exists := matchedRunVerdict[v.RunID]; !exists {
					matchedRunVerdict[v.RunID] = v.Value
				}
			}
		}
	}

	var where []string
	var args []any
	if ws := strings.TrimSpace(f.Workspace); ws != "" {
		where = append(where, `r.workspace = ?`)
		args = append(args, ws)
	}
	if sid := strings.TrimSpace(f.SessionID); sid != "" {
		where = append(where, `r.session_id = ?`)
		args = append(args, sid)
	}
	q := `SELECT r.id, r.session_id,
		COALESCE(rt.responses, 0),
		COALESCE(rt.cost_pico, 0),
		COALESCE(rt.unpriced, 0),
		COALESCE(rt.sub_responses, 0),
		COALESCE(rt.sub_cost_pico, 0),
		COALESCE(rt.sub_priced, 0)
	FROM runs r
	LEFT JOIN run_totals rt ON rt.run_id = r.id`
	if len(where) > 0 {
		q += ` WHERE ` + strings.Join(where, ` AND `)
	}

	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return KeptOutcomeCost{}, err
	}
	defer rows.Close()

	unitSeen := map[string]bool{}
	sessionToUnit := map[string]string{}
	runToUnit := map[string]string{}

	var sumKnownPico int64
	var totalResponses, pricedResponses int64

	for rows.Next() {
		var runIDNum int64
		var sessionID string
		var responses, costPico, unpriced, subResponses, subCostPico, subPriced int64
		if err := rows.Scan(&runIDNum, &sessionID, &responses, &costPico, &unpriced, &subResponses, &subCostPico, &subPriced); err != nil {
			return KeptOutcomeCost{}, err
		}
		runIDStr := strconv.FormatInt(runIDNum, 10)
		if len(filterTags) > 0 {
			_, sessOK := matchedSessionVerdict[sessionID]
			_, runOK := matchedRunVerdict[runIDStr]
			if (sessionID == "" || !sessOK) && !runOK {
				continue
			}
		}
		unitKey := "run:" + runIDStr
		if sessionID != "" {
			unitKey = "session:" + sessionID
			sessionToUnit[sessionID] = unitKey
		}
		runToUnit[runIDStr] = unitKey
		unitSeen[unitKey] = true

		sumKnownPico += costPico + subCostPico
		totalResponses += responses
		meteredPriced := responses - subResponses - unpriced
		if meteredPriced < 0 {
			meteredPriced = 0
		}
		pricedResponses += meteredPriced + subPriced
	}
	if err := rows.Err(); err != nil {
		return KeptOutcomeCost{}, err
	}

	if len(filterTags) == 0 {
		verdicts, err = listVerdicts(ctx, db, VerdictFilter{})
		if err != nil {
			return KeptOutcomeCost{}, err
		}
	}

	unitVerdict := map[string]VerdictValue{}
	for _, v := range verdicts {
		var unitKey string
		if v.SessionID != "" {
			if k, ok := sessionToUnit[v.SessionID]; ok {
				unitKey = k
			}
		}
		if unitKey == "" && v.RunID != "" {
			if k, ok := runToUnit[v.RunID]; ok {
				unitKey = k
			}
		}
		if unitKey == "" {
			if strings.TrimSpace(f.Workspace) != "" {
				continue
			}
			if sid := strings.TrimSpace(f.SessionID); sid != "" && v.SessionID != sid {
				continue
			}
			if v.SessionID != "" {
				unitKey = "session:" + v.SessionID
			} else {
				unitKey = "run:" + v.RunID
			}
			unitSeen[unitKey] = true
		}
		if _, already := unitVerdict[unitKey]; !already {
			unitVerdict[unitKey] = v.Value
		}
	}

	var ratedUnits, unratedUnits, keepCount, redoCount, discardCount int64
	for unitKey := range unitSeen {
		val, ok := unitVerdict[unitKey]
		if !ok {
			unratedUnits++
			continue
		}
		ratedUnits++
		switch val {
		case VerdictKeep:
			keepCount++
		case VerdictRedo:
			redoCount++
		case VerdictDiscard:
			discardCount++
		}
	}

	totalUnits := int64(len(unitSeen))
	sumKnownUSD := float64(sumKnownPico) / 1e12
	var costPerKept *float64
	if keepCount > 0 {
		c := sumKnownUSD / float64(keepCount)
		costPerKept = &c
	}

	var pricingRatio float64
	if totalResponses > 0 {
		pricingRatio = float64(pricedResponses) / float64(totalResponses)
	}
	var verdictRatio float64
	if totalUnits > 0 {
		verdictRatio = float64(ratedUnits) / float64(totalUnits)
	}

	return KeptOutcomeCost{
		SumKnownUSD:    sumKnownUSD,
		SumKnownPico:   sumKnownPico,
		KeptCount:      keepCount,
		CostPerKeptUSD: costPerKept,
		PricingCoverage: PricingCoverage{
			TotalResponses:    totalResponses,
			PricedResponses:   pricedResponses,
			UnpricedResponses: totalResponses - pricedResponses,
			Ratio:             pricingRatio,
		},
		VerdictCoverage: VerdictCoverage{
			TotalUnits:   totalUnits,
			RatedUnits:   ratedUnits,
			UnratedUnits: unratedUnits,
			KeepCount:    keepCount,
			RedoCount:    redoCount,
			DiscardCount: discardCount,
			Ratio:        verdictRatio,
		},
	}, nil
}
