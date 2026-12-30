package pricing

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ReasonNoProviderAPI marks metered providers without a billing read-back API
// (§10.3, §15). Exactly one finding per provider is emitted, never one per run.
const ReasonNoProviderAPI = "no_provider_api"

// CostActualGrain records the grain at which actual dollars were reported (§10.2).
type CostActualGrain string

const (
	CostActualGrainEvent   CostActualGrain = "event"
	CostActualGrainSession CostActualGrain = "session"
	CostActualGrainDay     CostActualGrain = "day"
	CostActualGrainAccount CostActualGrain = "account"
)

// ValidCostActualGrain reports whether g is one of {event, session, day, account}.
func ValidCostActualGrain(g CostActualGrain) bool {
	switch g {
	case CostActualGrainEvent, CostActualGrainSession, CostActualGrainDay, CostActualGrainAccount:
		return true
	default:
		return false
	}
}

// AttributionGrain records the credential-topology grain of attribution (§10.2).
type AttributionGrain string

const (
	AttributionGrainRequest   AttributionGrain = "request"
	AttributionGrainKey       AttributionGrain = "key"
	AttributionGrainWorkspace AttributionGrain = "workspace"
	AttributionGrainProject   AttributionGrain = "project"
	AttributionGrainUser      AttributionGrain = "user"
	AttributionGrainDay       AttributionGrain = "day"
)

// ValidAttributionGrain reports whether g is one of {request, key, workspace, project, user, day}.
func ValidAttributionGrain(g AttributionGrain) bool {
	switch g {
	case AttributionGrainRequest, AttributionGrainKey, AttributionGrainWorkspace,
		AttributionGrainProject, AttributionGrainUser, AttributionGrainDay:
		return true
	default:
		return false
	}
}

// WorkSourceKind identifies how a metadata-only aggregate record was ingested.
type WorkSourceKind string

const (
	WorkSourceAdminAPI WorkSourceKind = "admin_api"
	WorkSourceCSV      WorkSourceKind = "csv"
	WorkSourceManual   WorkSourceKind = "manual"
)

// ErrContentFieldForbidden is returned when an input payload contains prompt,
// response, or local transcript fields (§10.3 metadata-only by construction).
var ErrContentFieldForbidden = errors.New("metadata-only violation: prompt/response content fields are forbidden")

// ErrEventGrainAttachment is returned when a caller attempts to attach a
// day-, workspace-, project-, session-, or account-grain actual as an event-grain actual.
var ErrEventGrainAttachment = errors.New("day/workspace-grain actuals cannot be attached as event-grain actuals")

var forbiddenContentFields = map[string]struct{}{
	"prompt":          {},
	"prompts":         {},
	"response":        {},
	"responses":       {},
	"completion":      {},
	"completions":     {},
	"message":         {},
	"messages":        {},
	"transcript":      {},
	"transcript_path": {},
	"transcript_body": {},
	"tool_args":       {},
	"tool_arguments":  {},
	"body":            {},
	"content":         {},
	"input_text":      {},
	"output_text":     {},
}

func isForbiddenContentField(name string) bool {
	norm := strings.ToLower(strings.TrimSpace(name))
	_, ok := forbiddenContentFields[norm]
	return ok
}

// KnownNoBillingAPIProvider reports whether provider is known to lack a
// billing read-back API at work (§10.3: Kilo, Cerebras, z.ai).
func KnownNoBillingAPIProvider(provider string) bool {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "kilo", "cerebras", "z.ai", "zai":
		return true
	default:
		return false
	}
}

// WorkAggregateRecord is one metadata-only aggregate usage/cost record (§10.2, §10.3).
// It never carries prompt/response bodies or local transcript paths.
type WorkAggregateRecord struct {
	Provider         string           `json:"provider"`
	Day              string           `json:"day"`
	Model            string           `json:"model,omitempty"`
	Source           WorkSourceKind   `json:"source,omitempty"`
	HasProviderAPI   *bool            `json:"has_provider_api,omitempty"`
	CostActualUSD    *float64         `json:"cost_actual_usd"`
	CostActualNull   string           `json:"cost_actual_null_reason,omitempty"`
	CostActualGrain  CostActualGrain  `json:"cost_actual_grain"`
	AttributionGrain AttributionGrain `json:"attribution_grain"`

	// Credential topology / identity metadata.
	WorkspaceID string `json:"workspace_id,omitempty"`
	ProjectID   string `json:"project_id,omitempty"`
	APIKeyID    string `json:"api_key_id,omitempty"`
	UserID      string `json:"user_id,omitempty"`
	AccountID   string `json:"account_id,omitempty"`
	SessionID   string `json:"session_id,omitempty"`
	RequestID   string `json:"request_id,omitempty"`

	// Token metadata (nil = unknown, never coalesced to 0).
	InputTokens      *int64 `json:"input_tokens,omitempty"`
	OutputTokens     *int64 `json:"output_tokens,omitempty"`
	CacheReadTokens  *int64 `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens *int64 `json:"cache_write_tokens,omitempty"`
	TotalTokens      *int64 `json:"total_tokens,omitempty"`
}

// Validate checks that r has valid grains, a non-empty provider, and valid UTC day if set.
func (r WorkAggregateRecord) Validate() error {
	if strings.TrimSpace(r.Provider) == "" {
		return fmt.Errorf("work record missing provider")
	}
	if !ValidCostActualGrain(r.CostActualGrain) {
		return fmt.Errorf("invalid cost_actual_grain %q (want event|session|day|account)", r.CostActualGrain)
	}
	if !ValidAttributionGrain(r.AttributionGrain) {
		return fmt.Errorf("invalid attribution_grain %q (want request|key|workspace|project|user|day)", r.AttributionGrain)
	}
	if r.Day != "" {
		if _, err := time.Parse("2006-01-02", r.Day); err != nil {
			return fmt.Errorf("invalid day %q (want YYYY-MM-DD): %w", r.Day, err)
		}
	}
	return nil
}

// HasTokenCounts reports whether r carries usable token metadata.
func (r WorkAggregateRecord) HasTokenCounts() bool {
	if r.TotalTokens != nil {
		return true
	}
	return r.InputTokens != nil && r.OutputTokens != nil
}

// HasAttributionIdentity reports whether r carries an identity matching its
// attribution_grain (day-only attribution has no credential/identity attribution).
func (r WorkAggregateRecord) HasAttributionIdentity() bool {
	switch r.AttributionGrain {
	case AttributionGrainRequest:
		return strings.TrimSpace(r.RequestID) != ""
	case AttributionGrainKey:
		return strings.TrimSpace(r.APIKeyID) != ""
	case AttributionGrainWorkspace:
		return strings.TrimSpace(r.WorkspaceID) != ""
	case AttributionGrainProject:
		return strings.TrimSpace(r.ProjectID) != ""
	case AttributionGrainUser:
		return strings.TrimSpace(r.UserID) != ""
	case AttributionGrainDay:
		return false
	default:
		return false
	}
}

// AttachActualToEvent guards against attaching day-, workspace-, project-,
// session-, or account-grain actuals as event-grain actuals (§10.2).
func AttachActualToEvent(r WorkAggregateRecord) (*float64, error) {
	if r.CostActualGrain != CostActualGrainEvent {
		return nil, fmt.Errorf("%w: got cost_actual_grain=%q attribution_grain=%q",
			ErrEventGrainAttachment, r.CostActualGrain, r.AttributionGrain)
	}
	if r.AttributionGrain == AttributionGrainDay ||
		r.AttributionGrain == AttributionGrainWorkspace ||
		r.AttributionGrain == AttributionGrainProject {
		return nil, fmt.Errorf("%w: attribution_grain=%q cannot be attached as event-grain actual",
			ErrEventGrainAttachment, r.AttributionGrain)
	}
	if r.CostActualUSD == nil {
		return nil, nil
	}
	v := *r.CostActualUSD
	return &v, nil
}

// CoverageDimension represents one axis of the two-dimensional coverage report (§10.2).
type CoverageDimension struct {
	Covered int      `json:"covered"`
	Total   int      `json:"total"`
	Ratio   *float64 `json:"ratio"`
	Grain   string   `json:"grain,omitempty"`
}

// TwoDimCoverage reports token_coverage and attribution_coverage separately (§10.2).
type TwoDimCoverage struct {
	TokenCoverage       CoverageDimension `json:"token_coverage"`
	AttributionCoverage CoverageDimension `json:"attribution_coverage"`
}

// ProviderFinding records a deduplicated provider-level finding (e.g., no_provider_api).
type ProviderFinding struct {
	Code     string `json:"code"`
	Provider string `json:"provider"`
	Message  string `json:"message"`
}

// WorkSummary is the metadata-only rollup returned by SummarizeWorkMetadata.
type WorkSummary struct {
	Records            []WorkAggregateRecord    `json:"records"`
	TotalActualUSD     *float64                 `json:"total_actual_usd"`
	Coverage           TwoDimCoverage           `json:"coverage"`
	ByCostActualGrain  map[CostActualGrain]int  `json:"by_cost_actual_grain"`
	ByAttributionGrain map[AttributionGrain]int `json:"by_attribution_grain"`
	Findings           []ProviderFinding        `json:"findings,omitempty"`
}

// SummarizeWorkMetadata aggregates metadata-only work records, computes
// two-dimensional coverage (token_coverage and attribution_coverage), and emits
// at most one no_provider_api finding per provider (including any prior findings).
func SummarizeWorkMetadata(records []WorkAggregateRecord, existingFindings []ProviderFinding) (WorkSummary, error) {
	out := WorkSummary{
		Records:            make([]WorkAggregateRecord, 0, len(records)),
		ByCostActualGrain:  make(map[CostActualGrain]int),
		ByAttributionGrain: make(map[AttributionGrain]int),
		Findings:           append([]ProviderFinding(nil), existingFindings...),
	}

	seenNoAPI := make(map[string]bool)
	for _, f := range existingFindings {
		if f.Code == ReasonNoProviderAPI {
			seenNoAPI[strings.ToLower(strings.TrimSpace(f.Provider))] = true
		}
	}

	var (
		totalActual       float64
		hasAnyActual      bool
		tokenCovered      int
		attrCovered       int
		attrGrainObserved = make(map[AttributionGrain]struct{})
		tokGrainObserved  = make(map[CostActualGrain]struct{})
	)

	for _, rec := range records {
		if err := rec.Validate(); err != nil {
			return WorkSummary{}, err
		}
		normProv := strings.ToLower(strings.TrimSpace(rec.Provider))
		noAPI := rec.CostActualNull == ReasonNoProviderAPI ||
			(rec.HasProviderAPI != nil && !*rec.HasProviderAPI) ||
			(KnownNoBillingAPIProvider(normProv) && rec.Source != WorkSourceAdminAPI)

		if noAPI {
			if rec.CostActualUSD == nil && rec.CostActualNull == "" {
				rec.CostActualNull = ReasonNoProviderAPI
			}
			if !seenNoAPI[normProv] {
				seenNoAPI[normProv] = true
				out.Findings = append(out.Findings, ProviderFinding{
					Code:     ReasonNoProviderAPI,
					Provider: normProv,
					Message:  fmt.Sprintf("provider %q has no billing read-back API; using manual/CSV metadata fallback", normProv),
				})
			}
		}

		if rec.CostActualUSD != nil {
			totalActual += *rec.CostActualUSD
			hasAnyActual = true
		}

		out.ByCostActualGrain[rec.CostActualGrain]++
		out.ByAttributionGrain[rec.AttributionGrain]++

		if rec.HasTokenCounts() {
			tokenCovered++
			tokGrainObserved[rec.CostActualGrain] = struct{}{}
		}
		if rec.HasAttributionIdentity() {
			attrCovered++
			attrGrainObserved[rec.AttributionGrain] = struct{}{}
		}

		out.Records = append(out.Records, rec)
	}

	if hasAnyActual {
		out.TotalActualUSD = &totalActual
	}

	n := len(out.Records)
	out.Coverage.TokenCoverage = CoverageDimension{
		Covered: tokenCovered,
		Total:   n,
		Grain:   singleOrMixedCostGrain(tokGrainObserved),
	}
	out.Coverage.AttributionCoverage = CoverageDimension{
		Covered: attrCovered,
		Total:   n,
		Grain:   singleOrMixedAttrGrain(attrGrainObserved),
	}
	if n > 0 {
		tr := float64(tokenCovered) / float64(n)
		ar := float64(attrCovered) / float64(n)
		out.Coverage.TokenCoverage.Ratio = &tr
		out.Coverage.AttributionCoverage.Ratio = &ar
	}

	return out, nil
}

func singleOrMixedCostGrain(m map[CostActualGrain]struct{}) string {
	if len(m) == 0 {
		return ""
	}
	if len(m) == 1 {
		for k := range m {
			return string(k)
		}
	}
	return "mixed"
}

func singleOrMixedAttrGrain(m map[AttributionGrain]struct{}) string {
	if len(m) == 0 {
		return ""
	}
	if len(m) == 1 {
		for k := range m {
			return string(k)
		}
	}
	return "mixed"
}

// checkJSONNoContentFields recursively rejects any object key matching forbidden
// prompt/response/transcript content fields.
func checkJSONNoContentFields(v any) error {
	switch x := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if isForbiddenContentField(k) {
				return fmt.Errorf("%w: %q", ErrContentFieldForbidden, k)
			}
			if err := checkJSONNoContentFields(x[k]); err != nil {
				return err
			}
		}
	case []any:
		for _, item := range x {
			if err := checkJSONNoContentFields(item); err != nil {
				return err
			}
		}
	}
	return nil
}

// ParseWorkMetadataJSON ingests metadata-only aggregate JSON payloads:
//   - a JSON array of WorkAggregateRecord
//   - an object {"records": [...]}
//   - a provider Admin API envelope {"provider": "...", "data": [{"starting_at"|"start_time", "results": [...]}]}
func ParseWorkMetadataJSON(data []byte, defaultProvider string) ([]WorkAggregateRecord, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("empty JSON payload")
	}

	var generic any
	if err := json.Unmarshal(trimmed, &generic); err != nil {
		return nil, fmt.Errorf("decode work metadata JSON: %w", err)
	}
	if err := checkJSONNoContentFields(generic); err != nil {
		return nil, err
	}

	// Case 1: top-level array of WorkAggregateRecord
	if trimmed[0] == '[' {
		var recs []WorkAggregateRecord
		if err := json.Unmarshal(trimmed, &recs); err != nil {
			return nil, fmt.Errorf("decode work records array: %w", err)
		}
		for i := range recs {
			applyWorkRecordDefaults(&recs[i], defaultProvider, WorkSourceAdminAPI)
		}
		return recs, nil
	}

	// Case 2: object envelope
	var env struct {
		Provider string          `json:"provider"`
		Records  json.RawMessage `json:"records"`
		Data     json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(trimmed, &env); err != nil {
		return nil, fmt.Errorf("decode work metadata envelope: %w", err)
	}
	prov := strings.TrimSpace(env.Provider)
	if prov == "" {
		prov = strings.TrimSpace(defaultProvider)
	}

	if len(env.Records) > 0 && string(bytes.TrimSpace(env.Records)) != "null" {
		var recs []WorkAggregateRecord
		if err := json.Unmarshal(env.Records, &recs); err != nil {
			return nil, fmt.Errorf("decode records field: %w", err)
		}
		for i := range recs {
			applyWorkRecordDefaults(&recs[i], prov, WorkSourceAdminAPI)
		}
		return recs, nil
	}

	if len(env.Data) > 0 && string(bytes.TrimSpace(env.Data)) != "null" {
		var buckets []adminAPIBucket
		if err := json.Unmarshal(env.Data, &buckets); err != nil {
			return nil, fmt.Errorf("decode data field: %w", err)
		}
		if len(buckets) == 0 {
			return []WorkAggregateRecord{}, nil
		}
		return parseAdminAPIBuckets(buckets, prov)
	}

	// Case 3: single WorkAggregateRecord object
	var single WorkAggregateRecord
	if err := json.Unmarshal(trimmed, &single); err != nil {
		return nil, fmt.Errorf("decode single work record: %w", err)
	}
	applyWorkRecordDefaults(&single, prov, WorkSourceAdminAPI)
	return []WorkAggregateRecord{single}, nil
}

type adminAPIBucket struct {
	StartingAt string           `json:"starting_at"`
	StartTime  *int64           `json:"start_time"`
	Day        string           `json:"day"`
	Results    []adminAPIResult `json:"results"`
	// Flat data item (no nested results)
	Provider         string           `json:"provider"`
	Model            string           `json:"model"`
	WorkspaceID      string           `json:"workspace_id"`
	ProjectID        string           `json:"project_id"`
	APIKeyID         string           `json:"api_key_id"`
	UserID           string           `json:"user_id"`
	AccountID        string           `json:"account_id"`
	Amount           json.RawMessage  `json:"amount"`
	CostActualUSD    *float64         `json:"cost_actual_usd"`
	CostActualGrain  CostActualGrain  `json:"cost_actual_grain"`
	AttributionGrain AttributionGrain `json:"attribution_grain"`
	InputTokens      *int64           `json:"input_tokens"`
	OutputTokens     *int64           `json:"output_tokens"`
	CacheReadTokens  *int64           `json:"cache_read_tokens"`
	CacheWriteTokens *int64           `json:"cache_write_tokens"`
	TotalTokens      *int64           `json:"total_tokens"`
}

type adminAPIResult struct {
	Provider                 string           `json:"provider"`
	Model                    string           `json:"model"`
	WorkspaceID              string           `json:"workspace_id"`
	ProjectID                string           `json:"project_id"`
	APIKeyID                 string           `json:"api_key_id"`
	UserID                   string           `json:"user_id"`
	AccountID                string           `json:"account_id"`
	Amount                   json.RawMessage  `json:"amount"`
	CostActualUSD            *float64         `json:"cost_actual_usd"`
	CostActualGrain          CostActualGrain  `json:"cost_actual_grain"`
	AttributionGrain         AttributionGrain `json:"attribution_grain"`
	InputTokens              *int64           `json:"input_tokens"`
	UncachedInputTokens      *int64           `json:"uncached_input_tokens"`
	OutputTokens             *int64           `json:"output_tokens"`
	CacheReadTokens          *int64           `json:"cache_read_tokens"`
	CacheReadInputTokens     *int64           `json:"cache_read_input_tokens"`
	InputCachedTokens        *int64           `json:"input_cached_tokens"`
	CacheWriteTokens         *int64           `json:"cache_write_tokens"`
	CacheCreationInputTokens *int64           `json:"cache_creation_input_tokens"`
	TotalTokens              *int64           `json:"total_tokens"`
}

func parseAdminAPIBuckets(buckets []adminAPIBucket, defaultProvider string) ([]WorkAggregateRecord, error) {
	var out []WorkAggregateRecord
	for _, b := range buckets {
		day := strings.TrimSpace(b.Day)
		if day == "" && b.StartingAt != "" {
			if t, err := time.Parse(time.RFC3339, b.StartingAt); err == nil {
				day = t.UTC().Format("2006-01-02")
			}
		}
		if day == "" && b.StartTime != nil {
			day = time.Unix(*b.StartTime, 0).UTC().Format("2006-01-02")
		}
		if len(b.Results) == 0 {
			cost, err := parseAmountField(b.CostActualUSD, b.Amount)
			if err != nil {
				return nil, err
			}
			rec := WorkAggregateRecord{
				Provider:         firstNonEmpty(b.Provider, defaultProvider),
				Day:              day,
				Model:            b.Model,
				Source:           WorkSourceAdminAPI,
				CostActualUSD:    cost,
				CostActualGrain:  b.CostActualGrain,
				AttributionGrain: b.AttributionGrain,
				WorkspaceID:      b.WorkspaceID,
				ProjectID:        b.ProjectID,
				APIKeyID:         b.APIKeyID,
				UserID:           b.UserID,
				AccountID:        b.AccountID,
				InputTokens:      b.InputTokens,
				OutputTokens:     b.OutputTokens,
				CacheReadTokens:  b.CacheReadTokens,
				CacheWriteTokens: b.CacheWriteTokens,
				TotalTokens:      b.TotalTokens,
			}
			applyWorkRecordDefaults(&rec, defaultProvider, WorkSourceAdminAPI)
			out = append(out, rec)
			continue
		}
		for _, res := range b.Results {
			cost, err := parseAmountField(res.CostActualUSD, res.Amount)
			if err != nil {
				return nil, err
			}
			inTok := firstInt64Ptr(res.InputTokens, res.UncachedInputTokens)
			crTok := firstInt64Ptr(res.CacheReadTokens, res.CacheReadInputTokens, res.InputCachedTokens)
			cwTok := firstInt64Ptr(res.CacheWriteTokens, res.CacheCreationInputTokens)
			rec := WorkAggregateRecord{
				Provider:         firstNonEmpty(res.Provider, b.Provider, defaultProvider),
				Day:              day,
				Model:            res.Model,
				Source:           WorkSourceAdminAPI,
				CostActualUSD:    cost,
				CostActualGrain:  res.CostActualGrain,
				AttributionGrain: res.AttributionGrain,
				WorkspaceID:      res.WorkspaceID,
				ProjectID:        res.ProjectID,
				APIKeyID:         res.APIKeyID,
				UserID:           res.UserID,
				AccountID:        res.AccountID,
				InputTokens:      inTok,
				OutputTokens:     res.OutputTokens,
				CacheReadTokens:  crTok,
				CacheWriteTokens: cwTok,
				TotalTokens:      res.TotalTokens,
			}
			applyWorkRecordDefaults(&rec, defaultProvider, WorkSourceAdminAPI)
			out = append(out, rec)
		}
	}
	return out, nil
}

func parseAmountField(explicit *float64, raw json.RawMessage) (*float64, error) {
	if explicit != nil {
		return explicit, nil
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	// String amount e.g. "12.34"
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return nil, err
		}
		s = strings.TrimSpace(s)
		if s == "" {
			return nil, nil
		}
		v, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return nil, fmt.Errorf("invalid amount string %q: %w", s, err)
		}
		return &v, nil
	}
	// Object amount e.g. {"value": 12.34, "currency": "usd"}
	if trimmed[0] == '{' {
		var obj struct {
			Value *float64 `json:"value"`
		}
		if err := json.Unmarshal(trimmed, &obj); err != nil {
			return nil, err
		}
		return obj.Value, nil
	}
	// Numeric amount
	var v float64
	if err := json.Unmarshal(trimmed, &v); err != nil {
		return nil, err
	}
	return &v, nil
}

// ParseWorkMetadataCSV ingests a CSV/manual fallback payload of metadata-only
// usage and cost rows, rejecting any prompt/response content columns.
func ParseWorkMetadataCSV(r io.Reader, defaultProvider string) ([]WorkAggregateRecord, error) {
	cr := csv.NewReader(r)
	cr.TrimLeadingSpace = true
	rows, err := cr.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("read work metadata CSV: %w", err)
	}
	if len(rows) == 0 {
		return nil, fmt.Errorf("empty CSV payload")
	}

	headers := make([]string, len(rows[0]))
	colIndex := make(map[string]int, len(rows[0]))
	for i, h := range rows[0] {
		norm := strings.ToLower(strings.TrimSpace(h))
		if isForbiddenContentField(norm) {
			return nil, fmt.Errorf("%w: %q", ErrContentFieldForbidden, h)
		}
		headers[i] = norm
		colIndex[norm] = i
	}

	get := func(row []string, names ...string) string {
		for _, name := range names {
			if idx, ok := colIndex[name]; ok && idx < len(row) {
				return strings.TrimSpace(row[idx])
			}
		}
		return ""
	}

	out := make([]WorkAggregateRecord, 0, len(rows)-1)
	for rowNum, row := range rows[1:] {
		if len(row) != len(headers) {
			return nil, fmt.Errorf("csv row %d: got %d columns, want %d", rowNum+2, len(row), len(headers))
		}
		rec := WorkAggregateRecord{
			Provider:         firstNonEmpty(get(row, "provider"), defaultProvider),
			Day:              get(row, "day", "date", "utc_day"),
			Model:            get(row, "model"),
			Source:           WorkSourceKind(firstNonEmpty(get(row, "source"), string(WorkSourceCSV))),
			CostActualNull:   get(row, "cost_actual_null_reason"),
			CostActualGrain:  CostActualGrain(get(row, "cost_actual_grain")),
			AttributionGrain: AttributionGrain(get(row, "attribution_grain")),
			WorkspaceID:      get(row, "workspace_id"),
			ProjectID:        get(row, "project_id"),
			APIKeyID:         get(row, "api_key_id"),
			UserID:           get(row, "user_id"),
			AccountID:        get(row, "account_id"),
			SessionID:        get(row, "session_id"),
			RequestID:        get(row, "request_id"),
		}

		if rawAPI := get(row, "has_provider_api"); rawAPI != "" {
			b, err := strconv.ParseBool(rawAPI)
			if err != nil {
				return nil, fmt.Errorf("csv row %d: invalid has_provider_api %q: %w", rowNum+2, rawAPI, err)
			}
			rec.HasProviderAPI = &b
		}
		if rawCost := get(row, "cost_actual_usd", "cost_usd", "amount_usd"); rawCost != "" {
			v, err := strconv.ParseFloat(rawCost, 64)
			if err != nil {
				return nil, fmt.Errorf("csv row %d: invalid cost %q: %w", rowNum+2, rawCost, err)
			}
			rec.CostActualUSD = &v
		}
		var err error
		if rec.InputTokens, err = parseOptionalInt64(get(row, "input_tokens")); err != nil {
			return nil, fmt.Errorf("csv row %d input_tokens: %w", rowNum+2, err)
		}
		if rec.OutputTokens, err = parseOptionalInt64(get(row, "output_tokens")); err != nil {
			return nil, fmt.Errorf("csv row %d output_tokens: %w", rowNum+2, err)
		}
		if rec.CacheReadTokens, err = parseOptionalInt64(get(row, "cache_read_tokens")); err != nil {
			return nil, fmt.Errorf("csv row %d cache_read_tokens: %w", rowNum+2, err)
		}
		if rec.CacheWriteTokens, err = parseOptionalInt64(get(row, "cache_write_tokens")); err != nil {
			return nil, fmt.Errorf("csv row %d cache_write_tokens: %w", rowNum+2, err)
		}
		if rec.TotalTokens, err = parseOptionalInt64(get(row, "total_tokens")); err != nil {
			return nil, fmt.Errorf("csv row %d total_tokens: %w", rowNum+2, err)
		}

		applyWorkRecordDefaults(&rec, defaultProvider, WorkSourceCSV)
		out = append(out, rec)
	}
	return out, nil
}

func applyWorkRecordDefaults(rec *WorkAggregateRecord, defaultProvider string, defaultSource WorkSourceKind) {
	if strings.TrimSpace(rec.Provider) == "" {
		rec.Provider = strings.TrimSpace(defaultProvider)
	}
	if rec.Source == "" {
		rec.Source = defaultSource
	}
	if rec.CostActualGrain == "" {
		if rec.Day != "" {
			rec.CostActualGrain = CostActualGrainDay
		} else {
			rec.CostActualGrain = CostActualGrainAccount
		}
	}
	if rec.AttributionGrain == "" {
		switch {
		case rec.RequestID != "":
			rec.AttributionGrain = AttributionGrainRequest
		case rec.APIKeyID != "":
			rec.AttributionGrain = AttributionGrainKey
		case rec.WorkspaceID != "":
			rec.AttributionGrain = AttributionGrainWorkspace
		case rec.ProjectID != "":
			rec.AttributionGrain = AttributionGrainProject
		case rec.UserID != "":
			rec.AttributionGrain = AttributionGrainUser
		default:
			rec.AttributionGrain = AttributionGrainDay
		}
	}
}

func parseOptionalInt64(s string) (*int64, error) {
	if s == "" {
		return nil, nil
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return nil, err
	}
	return &v, nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func firstInt64Ptr(vals ...*int64) *int64 {
	for _, v := range vals {
		if v != nil {
			return v
		}
	}
	return nil
}
