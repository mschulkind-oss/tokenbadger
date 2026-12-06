package spend

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const metadataCoverageNote = "Metadata only; absent transcripts, missing request IDs, failed attempts, recorder failures and mod model.complete calls are not captured usage."
const metadataLineLimit = 16 * 1024

var metadataFlags = []string{"CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY", "CLAUDE_CODE_USE_MANTLE", "CLAUDE_CODE_USE_ANTHROPIC_AWS", "CLAUDE_CODE_USE_ANTHROPIC_GOOGLE_CLOUD", "CLAUDE_CODE_USE_GATEWAY", "CLAUDE_CODE_PROVIDER_MANAGED_BY_HOST"}
var metadataEndpoints = []string{"ANTHROPIC_BASE_URL", "ANTHROPIC_BEDROCK_BASE_URL", "ANTHROPIC_BEDROCK_MANTLE_BASE_URL", "ANTHROPIC_AWS_BASE_URL", "ANTHROPIC_VERTEX_BASE_URL", "ANTHROPIC_FOUNDRY_BASE_URL", "AWS_ENDPOINT_URL", "AWS_ENDPOINT_URL_BEDROCK_RUNTIME", "AWS_ENDPOINT_URL_BEDROCK"}
var metadataID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,255}$`)
var metadataModel = regexp.MustCompile(`^(?:(?:global|us|eu|apac|in)\.)?(?:anthropic\.)?claude-[a-z0-9][a-z0-9._:-]{0,190}(?:\[1m\])?$`)
var cloudUsageModel = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:\[\]-]{0,255}$`)
var metadataWriter = regexp.MustCompile(`^[0-9a-f]{32}$`)
var metadataTimestamp = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}\.[0-9]{3}Z$`)

type joinKey struct{ Session, Request string }
type ClaudeMetadataRecord struct {
	Producer          string            `json:"producer,omitempty"`
	SchemaVersion     int               `json:"schema_version"`
	RecordType        string            `json:"record_type"`
	WriterID          string            `json:"writer_id"`
	Sequence          int64             `json:"sequence"`
	CapturedAt        string            `json:"captured_at"`
	SessionID         *string           `json:"session_id"`
	RequestID         *string           `json:"request_id"`
	TelemetryModel    *string           `json:"telemetry_model"`
	Provider          *string           `json:"provider"`
	ProviderEvidence  string            `json:"provider_evidence"`
	ProviderReason    *string           `json:"provider_reason"`
	RequestedModel    *string           `json:"requested_model"`
	Route             *string           `json:"route"`
	Tier              *string           `json:"tier"`
	Flags             map[string]string `json:"flags"`
	EndpointOverrides map[string]string `json:"endpoint_overrides"`
	Diagnostics       []string          `json:"diagnostics"`
}
type MetadataReference struct {
	ClaudeMetadataRecord
	Path   string `json:"path"`
	Offset int64  `json:"offset"`
	Stale  bool   `json:"stale"`
}
type BillingMetadata struct {
	SchemaVersion    int                 `json:"schema_version"`
	Status           string              `json:"status"`
	SessionID        *string             `json:"session_id"`
	RequestID        *string             `json:"request_id"`
	Provider         *string             `json:"provider"`
	ProviderEvidence string              `json:"provider_evidence"`
	Enriched         bool                `json:"enriched"`
	Reasons          []string            `json:"reasons"`
	Records          []MetadataReference `json:"records"`
}
type ClaudeMetadataScan struct {
	FilesStatted       int   `json:"files_statted"`
	FilesOpened        int   `json:"files_opened"`
	FilesHashed        int   `json:"files_hashed"`
	CheckpointBytes    int64 `json:"checkpoint_bytes"`
	BytesRead          int64 `json:"bytes_read"`
	LinesRead          int   `json:"lines_read"`
	RecordsDecoded     int   `json:"records_decoded"`
	KeysReconciled     int   `json:"keys_reconciled"`
	RequestsReconciled int   `json:"requests_reconciled"`
}
type ClaudeMetadataSummary struct {
	SchemaVersion     int          `json:"schema_version"`
	Records           int64        `json:"records"`
	JoinableRecords   int64        `json:"joinable_records"`
	UnjoinableRecords int64        `json:"unjoinable_records"`
	MatchedKeys       int64        `json:"matched_keys"`
	UnmatchedKeys     int64        `json:"unmatched_keys"`
	AmbiguousKeys     int64        `json:"ambiguous_keys"`
	ConflictKeys      int64        `json:"conflict_keys"`
	StaleKeys         int64        `json:"stale_keys"`
	Diagnostics       []Diagnostic `json:"diagnostics"`
	CoverageNote      string       `json:"coverage_note"`
}

// DefaultClaudeProjectsRoot is shared by host discovery and CLI fallback roots.
// Invalid overrides never fall back to HOME, and errors never echo the value.
func DefaultClaudeProjectsRoot() (string, error) {
	base := os.Getenv("CLAUDE_CONFIG_DIR")
	if base == "" {
		base = os.Getenv("HOME")
		if err := validateAbsoluteRoot(base); err != nil {
			return "", err
		}
		base = filepath.Join(base, ".claude")
	}
	if err := validateAbsoluteRoot(base); err != nil {
		return "", err
	}
	return filepath.Join(filepath.Clean(base), "projects"), nil
}
func validateAbsoluteRoot(s string) error {
	if s == "" || !filepath.IsAbs(s) {
		return fmt.Errorf("invalid Claude projects root configuration")
	}
	for _, r := range s {
		if r < 32 || r == 127 {
			return fmt.Errorf("invalid Claude projects root configuration")
		}
	}
	for _, p := range strings.Split(s, "/") {
		if p == ".." {
			return fmt.Errorf("invalid Claude projects root configuration")
		}
	}
	return nil
}

func metadataProvider(flags, endpoints map[string]string) (*string, string, *string) {
	unknown := func(r string) (*string, string, *string) { return nil, "unknown", ptr(r) }
	host := flags[metadataFlags[7]]
	if host != "unset" && host != "unreadable" {
		return unknown("host-managed")
	}
	for _, v := range flags {
		if v == "unreadable" {
			return unknown("env-read-failed")
		}
	}
	for _, v := range endpoints {
		if v == "unreadable" {
			return unknown("env-read-failed")
		}
	}
	for _, v := range endpoints {
		if v == "set" {
			return unknown("custom-endpoint")
		}
	}
	enabled := []string{}
	for _, k := range metadataFlags[:7] {
		if flags[k] == "invalid" {
			return unknown("unrecognized-env")
		}
		if flags[k] == "on" {
			enabled = append(enabled, k)
		}
	}
	if len(enabled) > 1 {
		return unknown("conflicting-backends")
	}
	if len(enabled) == 0 {
		return unknown("backend-unproven")
	}
	switch enabled[0] {
	case metadataFlags[0]:
		return ptr("amazon-bedrock"), "native-bedrock-env", nil
	case metadataFlags[1]:
		return ptr("non-bedrock"), "native-vertex-env", nil
	case metadataFlags[2]:
		return ptr("non-bedrock"), "native-foundry-env", nil
	}
	return unknown("unsupported-backend")
}

// Duplicate keys are refused recursively before decoding into an allowlisted
// struct. Decoder.DisallowUnknownFields alone silently accepts duplicate keys.
func uniqueJSON(d *json.Decoder) error {
	tok, err := d.Token()
	if err != nil {
		return err
	}
	if delim, ok := tok.(json.Delim); ok {
		switch delim {
		case '{':
			seen := map[string]bool{}
			for d.More() {
				k, err := d.Token()
				if err != nil {
					return err
				}
				s, ok := k.(string)
				if !ok || seen[s] {
					return fmt.Errorf("duplicate key")
				}
				seen[s] = true
				if err = uniqueJSON(d); err != nil {
					return err
				}
			}
			end, err := d.Token()
			if err != nil || end != json.Delim('}') {
				return fmt.Errorf("object")
			}
		case '[':
			for d.More() {
				if err := uniqueJSON(d); err != nil {
					return err
				}
			}
			end, err := d.Token()
			if err != nil || end != json.Delim(']') {
				return fmt.Errorf("array")
			}
		default:
			return fmt.Errorf("delimiter")
		}
	}
	return nil
}
func parseClaudeMetadata(line []byte) (ClaudeMetadataRecord, string) {
	r := ClaudeMetadataRecord{}
	invalid := "claude-metadata-invalid-record"
	if len(line) > metadataLineLimit || !utf8.Valid(line) {
		return r, invalid
	}
	d := json.NewDecoder(bytes.NewReader(line))
	d.UseNumber()
	if err := uniqueJSON(d); err != nil {
		return r, "claude-metadata-malformed-line"
	}
	if _, err := d.Token(); err != io.EOF {
		return r, "claude-metadata-malformed-line"
	}
	var keys map[string]json.RawMessage
	if json.Unmarshal(line, &keys) != nil {
		return r, invalid
	}
	_, generic := keys["producer"]
	if (generic && len(keys) != 18) || (!generic && len(keys) != 17) {
		return r, invalid
	}
	for _, k := range []string{"schema_version", "record_type", "writer_id", "sequence", "captured_at", "session_id", "request_id", "telemetry_model", "provider", "provider_evidence", "provider_reason", "requested_model", "route", "tier", "flags", "endpoint_overrides", "diagnostics"} {
		if _, ok := keys[k]; !ok {
			return r, invalid
		}
	}
	var version int
	if json.Unmarshal(keys["schema_version"], &version) == nil && version != 1 {
		return r, "claude-metadata-unsupported-version"
	}
	d = json.NewDecoder(bytes.NewReader(line))
	d.DisallowUnknownFields()
	if d.Decode(&r) != nil || (generic && r.Producer != "claude-code") {
		return ClaudeMetadataRecord{}, invalid
	}
	if r.SchemaVersion != 1 || r.RecordType != "request" || !metadataWriter.MatchString(r.WriterID) || r.Sequence < 1 || r.Sequence > 9007199254740991 || !metadataTimestamp.MatchString(r.CapturedAt) {
		return r, invalid
	}
	t, err := time.Parse("2006-01-02T15:04:05.000Z", r.CapturedAt)
	if err != nil || t.Year() < 1 || t.Format("2006-01-02T15:04:05.000Z") != r.CapturedAt {
		return r, invalid
	}
	if r.RequestedModel != nil || r.Route != nil || r.Tier != nil {
		return r, invalid
	}
	for _, p := range []*string{r.SessionID, r.RequestID} {
		if p != nil && !metadataID.MatchString(*p) {
			return r, invalid
		}
	}
	if r.TelemetryModel != nil {
		model := *r.TelemetryModel
		if generic {
			if !cloudUsageModel.MatchString(model) || strings.HasPrefix(strings.ToLower(model), "arn:") {
				return r, invalid
			}
		} else if !metadataModel.MatchString(model) {
			return r, invalid
		}
	}
	if len(r.Flags) != len(metadataFlags) || len(r.EndpointOverrides) != len(metadataEndpoints) {
		return r, invalid
	}
	for _, k := range metadataFlags {
		v, ok := r.Flags[k]
		if !ok || (v != "unset" && v != "off" && v != "on" && v != "invalid" && v != "unreadable") {
			return r, invalid
		}
	}
	for _, k := range metadataEndpoints {
		v, ok := r.EndpointOverrides[k]
		if !ok || (v != "unset" && v != "set" && v != "unreadable") {
			return r, invalid
		}
	}
	if generic {
		host := r.Flags["CLAUDE_CODE_PROVIDER_MANAGED_BY_HOST"]
		if host != "unset" && host != "on" && host != "unreadable" {
			return r, invalid
		}
	}
	provider, evidence, reason := metadataProvider(r.Flags, r.EndpointOverrides)
	if generic {
		switch evidence {
		case "native-vertex-env":
			provider = ptr("google-vertex-ai")
		case "native-foundry-env":
			provider = ptr("azure-ai-foundry")
		}
	}
	if encode(r.Provider) != encode(provider) || r.ProviderEvidence != evidence || encode(r.ProviderReason) != encode(reason) {
		return r, invalid
	}
	if r.Diagnostics == nil || !sort.StringsAreSorted(r.Diagnostics) {
		return r, invalid
	}
	seen := map[string]bool{}
	for _, c := range r.Diagnostics {
		if seen[c] {
			return r, invalid
		}
		seen[c] = true
		switch c {
		case "model-missing", "model-invalid", "request-id-missing", "request-id-invalid", "session-id-missing", "session-id-invalid":
		default:
			return r, invalid
		}
	}
	for _, v := range []struct {
		p *string
		k string
	}{{r.SessionID, "session-id"}, {r.RequestID, "request-id"}, {r.TelemetryModel, "model"}} {
		n := 0
		if seen[v.k+"-missing"] {
			n++
		}
		if seen[v.k+"-invalid"] {
			n++
		}
		if (v.p == nil && n != 1) || (v.p != nil && n != 0) {
			return r, invalid
		}
	}
	return r, ""
}
func recordKey(r ClaudeMetadataRecord) joinKey { return joinKey{str(r.SessionID), str(r.RequestID)} }
func eventKey(e Event) joinKey                 { return joinKey{str(e.SessionID), str(e.RequestID)} }
func (k joinKey) complete() bool {
	return metadataID.MatchString(k.Session) && metadataID.MatchString(k.Request)
}
func metadataSemantic(r ClaudeMetadataRecord) string {
	r.WriterID = ""
	r.Sequence = 0
	r.CapturedAt = ""
	return encode(r)
}
func providerCategory(p string) string {
	if p == "" {
		return ""
	}
	if p == "bedrock" || p == "amazon-bedrock" {
		return "amazon-bedrock"
	}
	return "non-bedrock"
}
