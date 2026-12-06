// Package quota captures privacy-safe provider allowance observations without
// deriving token usage, spend, or account identity.
package activityquota

import "time"

const (
	SchemaVersion   = 1
	RetentionDays   = 7
	MaxObservations = 10000
)

type Diagnostic struct {
	Code  string `json:"code"`
	Count int    `json:"count"`
}
type Retention struct {
	Days            int  `json:"days"`
	MaxObservations int  `json:"maxObservations"`
	Truncated       bool `json:"truncated"`
}
type ReportedAmounts struct {
	LimitDollars     *float64 `json:"limitDollars"`
	UsedDollars      *float64 `json:"usedDollars"`
	RemainingDollars *float64 `json:"remainingDollars"`
}
type Window struct {
	ID                 string           `json:"id"`
	Label              string           `json:"label"`
	UtilizationPercent *float64         `json:"utilizationPercent"`
	ResetsAt           *time.Time       `json:"resetsAt"`
	Available          *bool            `json:"available"`
	Limit              *float64         `json:"limit"`
	Remaining          *float64         `json:"remaining"`
	Unit               *string          `json:"unit"`
	Reported           *ReportedAmounts `json:"reported"`

	AllowancePercentOfWeekly *float64 `json:"allowancePercentOfWeekly,omitempty"`
	UsedPercentOfWeekly      *float64 `json:"usedPercentOfWeekly,omitempty"`
}
type ExtraUsage struct {
	Enabled            *bool    `json:"enabled"`
	UserDisabled       *bool    `json:"userDisabled"`
	SpendLimitReached  *bool    `json:"spendLimitReached"`
	UtilizationPercent *float64 `json:"utilizationPercent"`
	MonthlyLimit       *float64 `json:"monthlyLimit"`
	UsedCredits        *float64 `json:"usedCredits"`
	DecimalPlaces      *int     `json:"decimalPlaces"`
	Currency           *string  `json:"currency"`
}
type Edge struct {
	WindowID         *string  `json:"windowId"`
	Kind             string   `json:"kind"`
	UtilizationDelta *float64 `json:"utilizationDelta"`
}
type Observation struct {
	SchemaVersion       int               `json:"schemaVersion"`
	ID                  string            `json:"id"`
	RunID               string            `json:"runId"`
	Provider            string            `json:"provider"`
	AccountKey          string            `json:"accountKey"`
	AccountLabel        string            `json:"accountLabel"`
	Identity            string            `json:"identity"`
	StartedAt           time.Time         `json:"startedAt"`
	ObservedAt          time.Time         `json:"observedAt"`
	PreviousSuccessAt   *time.Time        `json:"previousSuccessAt"`
	Status              string            `json:"status"`
	HTTPStatus          *int              `json:"httpStatus"`
	RetryAfterSeconds   *float64          `json:"retryAfterSeconds"`
	NextAttemptAt       time.Time         `json:"nextAttemptAt"`
	DurationSeconds     float64           `json:"durationSeconds"`
	Windows             []Window          `json:"windows"`
	ExtraUsage          *ExtraUsage       `json:"extraUsage"`
	Edges               []Edge            `json:"edges"`
	IgnoredKeys         []string          `json:"ignoredKeys,omitempty"`
	IgnoredKeysOmitted  int               `json:"ignoredKeysOmitted,omitempty"`
	IgnoredShape        map[string]string `json:"ignoredShape,omitempty"`
	IgnoredShapeOmitted int               `json:"ignoredShapeOmitted,omitempty"`
}
type Account struct {
	Provider      string       `json:"provider"`
	AccountKey    string       `json:"accountKey"`
	AccountLabel  string       `json:"accountLabel"`
	Identity      string       `json:"identity"`
	Coverage      string       `json:"coverage"`
	Freshness     string       `json:"freshness"`
	Latest        *Observation `json:"latest"`
	Current       *Observation `json:"current"`
	Previous      *Observation `json:"previous"`
	NextAttemptAt *time.Time   `json:"nextAttemptAt"`
}
type Snapshot struct {
	SchemaVersion int          `json:"schemaVersion"`
	Mode          string       `json:"mode"`
	Status        string       `json:"status"`
	GeneratedAt   time.Time    `json:"generatedAt"`
	Accounts      []Account    `json:"accounts"`
	Diagnostics   []Diagnostic `json:"diagnostics"`
	Retention     Retention    `json:"retention"`
}
type History struct {
	SchemaVersion int           `json:"schemaVersion"`
	Mode          string        `json:"mode"`
	GeneratedAt   time.Time     `json:"generatedAt"`
	Observations  []Observation `json:"observations"`
	Truncated     bool          `json:"truncated"`
	Diagnostics   []Diagnostic  `json:"diagnostics"`
}

func Initial(mode, status string) Snapshot {
	return Snapshot{SchemaVersion: SchemaVersion, Mode: mode, Status: status, GeneratedAt: time.Now().UTC(),
		Accounts: []Account{}, Diagnostics: []Diagnostic{},
		Retention: Retention{Days: RetentionDays, MaxObservations: MaxObservations}}
}

// Demo returns deterministic synthetic content and never starts an adapter.
func Demo(now time.Time) Snapshot {
	now = now.UTC()
	return Snapshot{SchemaVersion: SchemaVersion, Mode: "demo", Status: "ready", GeneratedAt: now,
		Accounts: []Account{}, Diagnostics: []Diagnostic{},
		Retention: Retention{Days: RetentionDays, MaxObservations: MaxObservations}}
}
