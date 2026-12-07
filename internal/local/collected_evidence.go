package local

import "time"

// ComparisonRequest is one schema-3 collected request observation with its
// opaque request and session keys.
type ComparisonRequest struct {
	Observation
	RequestKey string `json:"request_key,omitempty"`
	SessionKey string `json:"session_key,omitempty"`
}

// ComparisonInput is the complete schema-3 collect projection, never a transcript.
type ComparisonInput struct {
	CoreEvidence
	CollectedAt time.Time           `json:"collected_at"`
	Collection  Collection          `json:"collection"`
	Schema      int                 `json:"schema"`
	Limited     bool                `json:"limited"`
	SDKLimited  bool                `json:"sdk_limited"`
	Since       time.Time           `json:"since"`
	AsOf        time.Time           `json:"as_of"`
	Requests    []ComparisonRequest `json:"requests"`
	SDK         []SDKObservation    `json:"sdk_observations"`
	Evidence    EvidenceCoverage    `json:"evidence_coverage"`
	Coverage    []Coverage          `json:"coverage"`
	Warnings    []Warning           `json:"warnings"`
}
