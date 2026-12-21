// Package event holds what an extractor observes in one line or one sidecar.
package event

import (
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/price"
)

// Harness names a history format.
type Harness string

const (
	Claude      Harness = "claude"      // Claude Code transcripts
	Pi          Harness = "pi"          // pi agent sessions
	Antigravity Harness = "antigravity" // Google Antigravity brain transcripts
)

// ResponseKind names what kind of model operation a response records. It keeps
// ordinary assistant responses distinct from pi compaction, branch-summary and
// other usage rows, and keeps completed compaction separate from a failed one.
const (
	ResponseKindAssistant        = "assistant"
	ResponseKindCompaction       = "compaction"
	ResponseKindCompactionFailed = "compaction_failed"
	ResponseKindBranchSummary    = "branch_summary"
	ResponseKindUsage            = "usage"
)

// RunKey identifies a run: harness, session id, agent id ("" for the main thread).
type RunKey struct {
	Harness Harness
	Session string
	Agent   string
}

// FileContext is what the collector knows about a file before decoding a line of it.
type FileContext struct {
	Harness  Harness
	Session  string // Claude: from the path; pi: the stored header id, else the uuid in the file name
	Agent    string // Claude: from agent-<id>.jsonl; pi: always ""
	Subagent bool   // Claude: file is under <session>/subagents/; pi: the header named a parent
	Source   Source // which decoder reads the file; derived from the path
	IDPrefix string // pi: session the response ids are keyed by; "" = Session

	// Carry is the pi session reader's carried model for this file, read and advanced line by line in file
	// order; nil means the reader carries nothing between lines.
	Carry *Carried
}

// Carried is a pi session file's carried model (a term the ledger design coins): the model and the provider
// classification of the nearest earlier response in the file that recorded a model, or of a later model_change
// row (the user switching models). A pi response recorded with no model, such as a compaction or branch
// summary, ran on that model and takes it. The zero value means nothing in the file has named a model yet.
// The model id is kept as recorded, exactly as facts.model is, with no length bound; the provider id is
// bounded like Response.OtherProvider.
type Carried struct {
	Model         string // "" none yet
	Bedrock       bool   // the response that set Model recorded Amazon Bedrock as its provider
	OtherProvider string // its recorded provider other than Bedrock, as Response.OtherProvider; "" none
}

// Source names the record format of a file within its harness.
type Source string

const (
	SourceHistory     Source = ""                // Claude transcript or pi session
	SourceCloudUsage  Source = "cloud-usage"     // Claude <projects>/.cloud-usage/claude-v2/*.jsonl
	SourceAutoMode    Source = "pi-automode"     // pi <session>-pi-automode.jsonl
	SourceRecap       Source = "pi-recap"        // pi <session>.jsonl.recap-usage.jsonl
	SourceWorkControl Source = "pi-work-control" // pi work-control/<dir>/{session-name,item-judge}.jsonl
)

// Response is one line's view of one model response.
type Response struct {
	Run             RunKey       // from the line's sessionId/agentId, else from FileContext
	ID              string       // Claude message.id; pi "<session>:<row id>"
	At              time.Time    // valid only when HasTime
	HasTime         bool         // false when the line has no parseable timestamp
	Model           string       // observed model; "" unknown
	WireModel       string       // Claude requestedModel; "" absent
	Tier            string       // service tier; "" absent
	Bedrock         bool         // provider evidence from the id, wire id or provider field
	Terminal        bool         // the line has a non-null stop reason, or is a pi non-message usage row
	Tokens          price.Tokens // nil pointer = counter absent on this line
	RequestID       string       // provider request id: Claude request id, pi validated OpenRouter response-body generation ID, or allowlisted providerResponse/header request id; "" absent
	ExtraRequestIDs []string     // additional distinct provider request ids for multi-request aggregated facts (e.g. multi-stage Pi compactions)

	// OtherProvider is pi's recorded provider when it is not Amazon Bedrock: a lowercase identifier of at
	// most 64 characters of [a-z0-9._-], or "?" when the recorded value is not one; "" when none is recorded
	// or it is Bedrock. A response with one is paid for elsewhere, so it is never priced.
	OtherProvider string

	// ModelInferred is set when the line recorded no model and Model is the file's carried model (see
	// Carried); Bedrock and OtherProvider then come from the carried model too unless the line recorded a provider.
	ModelInferred bool

	// Kind is the response's operation kind: ResponseKindAssistant for an ordinary pi message row,
	// ResponseKindCompaction or ResponseKindCompactionFailed for pi compaction rows, ResponseKindBranchSummary,
	// ResponseKindUsage, or the pi row's recorded kind for a usage row. Empty for Claude responses.
	Kind string
}

// Record is one cloud-usage collector.api_request record: one API call, observed outside the transcript.
type Record struct {
	RequestID   string // provider request id
	Session     string
	At          time.Time // valid only when HasTime
	HasTime     bool
	Model       string // response model id; "" unknown
	WireModel   string // configured model id; "" unknown
	Bedrock     bool   // the record's configuration.bedrock is "on"
	QuerySource string // bounded label of what made the call; "" unknown
	Tokens      price.Tokens
}

// Launch is a Claude Agent tool call seen in a parent transcript.
type Launch struct {
	Parent    RunKey    // run that made the call
	ToolUseID string    // tool call id
	Alias     string    // requested model alias; "" absent
	AgentType string    // "" absent
	Effort    string    // "" absent
	At        time.Time // valid only when HasTime
	HasTime   bool
}

// LaunchResult is the tool result line that answers a Claude Agent launch.
type LaunchResult struct {
	Parent        RunKey // run whose transcript holds the result
	ToolUseID     string // the launch's tool call id
	ChildAgent    string // child agent id; "" absent
	ResolvedModel string // resolved model id; "" absent
}

// Sidecar is one subagent sidecar file, read whole.
type Sidecar struct {
	Harness        Harness
	Session        string // parent session
	Agent          string // child agent id from the file name
	ToolUseID      string // launching tool call id; "" absent
	Alias          string // requested alias; "" absent
	AgentType      string // "" absent
	Effort         string // requested effort; "" absent
	Depth          *int64 // nil absent
	RequestedModel string // unused in slice 1; always ""
	ResolvedModel  string // unused in slice 1; always ""
}

// Header is a pi session's first line.
type Header struct {
	Session       string // header id
	Cwd           string // "" absent
	ParentSession string // parent's file path as recorded; "" for a top-level session
}

// Skip names why a line yields no response.
type Skip string

const (
	SkipNone       Skip = ""
	SkipSynthetic  Skip = "synthetic"    // model is the harness's synthetic marker
	SkipAPIError   Skip = "api-error"    // the harness flags an API error message
	SkipMalformed  Skip = "malformed"    // not a JSON object
	SkipOversize   Skip = "oversize"     // over 64 MiB; set by the collector only
	SkipIncomplete Skip = "incomplete"   // a usage record lacks a field the merge needs
	SkipOther      Skip = "other-record" // a record type this reader ignores
)

// Line is everything extracted from one complete line.
type Line struct {
	Responses []Response
	Launches  []Launch
	Results   []LaunchResult
	Records   []Record
	Header    *Header
	Cwd       string // first working directory on the line; "" absent
	Skip      Skip
}
