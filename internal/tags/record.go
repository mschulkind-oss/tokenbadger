// Package tags is the append-only tag annotation store (design §5): agent-
// written records in a JSONL file beside the quota logs. Edits and deletes
// are forbidden; a correction is a new record with `supersedes`. It imports
// stdlib only.
package tags

import (
	"fmt"
	"path/filepath"
	"regexp"
	"time"
)

// FileName is the store's name inside the durable dir.
const FileName = "tag_annotations.jsonl"

// Path resolves the store inside a durable dir.
func Path(durableDir string) string {
	return filepath.Join(durableDir, FileName)
}

// Resolve picks the store path in the documented order: an explicit flag,
// then the configured tags.path, then the durable dir's default. The jail's
// default durable dir is read-only, which is why the first two exist.
func Resolve(explicit, configured, durableDir string) string {
	if explicit != "" {
		return explicit
	}
	if configured != "" {
		return configured
	}
	return Path(durableDir)
}

// Record is one line of the store. `tombstone` is additive (absent = false,
// PA-4): a removal is a record that supersedes a slug and adds no new one,
// so nothing on disk is ever rewritten.
type Record struct {
	Slug       string     `json:"slug"`
	Label      string     `json:"label"`
	Since      time.Time  `json:"since"`
	Until      *time.Time `json:"until"`
	Notes      string     `json:"notes,omitempty"`
	CreatedBy  string     `json:"created_by"`
	CreatedAt  time.Time  `json:"created_at"`
	Supersedes *string    `json:"supersedes"`
	Tombstone  bool       `json:"tombstone"`
}

// Error is a validation failure carrying its stable code.
type Error struct {
	Code   string
	Detail string
}

func (e *Error) Error() string {
	if e.Detail == "" {
		return e.Code
	}
	return e.Code + ": " + e.Detail
}

func errf(code, format string, args ...any) error {
	return &Error{Code: code, Detail: fmt.Sprintf(format, args...)}
}

// Validation codes.
const (
	CodeSlugInvalid        = "slug_invalid"
	CodeLabelRequired      = "label_required"
	CodeSinceInvalid       = "since_invalid"
	CodeUntilBeforeSince   = "until_before_since"
	CodeSupersedesRequired = "supersedes_required"
	CodeSupersedesUnknown  = "supersedes_unknown"
	CodeDuplicateSlug      = "duplicate_slug"
	CodeCreatedByInvalid   = "created_by_invalid"
	CodeCreatedAtInvalid   = "created_at_invalid"
	CodeRecordInvalid      = "tag_record_invalid"
)

var slugPattern = regexp.MustCompile(`^[a-z0-9-]{1,64}$`)

// Validate checks one record's own fields. Uniqueness is a property of the
// current state, not of a record, so it is enforced by Add.
func (r Record) Validate() error {
	if !slugPattern.MatchString(r.Slug) {
		return errf(CodeSlugInvalid, "%q", r.Slug)
	}
	if r.Label == "" {
		return errf(CodeLabelRequired, "%q", r.Slug)
	}
	if r.Since.IsZero() {
		return errf(CodeSinceInvalid, "%q", r.Slug)
	}
	if r.Until != nil && !r.Since.Before(*r.Until) {
		return errf(CodeUntilBeforeSince, "%q", r.Slug)
	}
	if r.Tombstone && r.Supersedes == nil {
		return errf(CodeSupersedesRequired, "%q", r.Slug)
	}
	switch r.CreatedBy {
	case "agent", "owner":
	default:
		return errf(CodeCreatedByInvalid, "%q", r.CreatedBy)
	}
	if r.CreatedAt.IsZero() {
		return errf(CodeCreatedAtInvalid, "%q", r.Slug)
	}
	return nil
}
