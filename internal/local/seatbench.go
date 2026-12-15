package local

import (
	"encoding/json"
	"io"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"time"
)

const MaxSeatbenchReceipts = 256
const maxSeatbenchBytes = 64 << 10

// SeatbenchEvidence describes whole invocations, not billable requests. It
// deliberately lives outside Result so no request rollup can add these tokens.
type SeatbenchEvidence struct {
	Invocations []SeatbenchInvocation `json:"seatbench_invocations"`
	Matched     int                   `json:"seatbench_matched"`
	Limited     bool                  `json:"seatbench_limited"`
}

type SeatbenchInvocation struct {
	RunKey       string `json:"run_key"`
	FallbackOnly bool   `json:"fallback_only"`
	seatbenchAccounting
}

type seatbenchAccounting struct {
	Attempt                 int       `json:"attempt"`
	Harness                 string    `json:"harness"`
	Model                   string    `json:"model"`
	StartedAt               time.Time `json:"started_at"`
	FinishedAt              time.Time `json:"finished_at"`
	Outcome                 string    `json:"outcome"`
	AccountingProvider      string    `json:"accounting_provider"`
	AccountingStatus        string    `json:"accounting_status"`
	InputConvention         string    `json:"input_convention"`
	OutputIncludesReasoning *bool     `json:"output_includes_reasoning"`
	InputTokens             *int64    `json:"input_tokens"`
	OutputTokens            *int64    `json:"output_tokens"`
	CacheReadTokens         *int64    `json:"cache_read_tokens"`
	CacheWriteTokens        *int64    `json:"cache_write_tokens"`
	ReasoningTokens         *int64    `json:"reasoning_tokens"`
}

type seatbenchReceipt struct {
	Version     int    `json:"version"`
	SweepID     string `json:"sweep_id"`
	TaskID      string `json:"task_id"`
	CandidateID string `json:"candidate_id"`
	RunID       string `json:"run_id"`
	seatbenchAccounting
}

var seatbenchRun = regexp.MustCompile(`/\.seatbench/runs/([^/]+)/([^/]+)/([^/]+)/attempts/([^/]+)/receipt\.json$`)
var seatbenchGrade = regexp.MustCompile(`/\.seatbench/sweeps/([^/]+)/grading-attempts/([^/]+)/receipt\.json$`)
var seatbenchLabel = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:-]{0,199}$`)

func readSeatbenchReceipt(path string) (seatbenchReceipt, bool) {
	var r seatbenchReceipt
	run, grade := seatbenchRun.FindStringSubmatch(path), seatbenchGrade.FindStringSubmatch(path)
	if (run == nil && grade == nil) || !corePrivate(path, false) {
		return r, false
	}
	f, err := coreOpen(path)
	if err != nil {
		return r, false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxSeatbenchBytes {
		return r, false
	}
	data, err := io.ReadAll(io.LimitReader(f, maxSeatbenchBytes+1))
	if err != nil || len(data) > maxSeatbenchBytes || json.Unmarshal(data, &r) != nil || r.Version != 1 {
		return r, false
	}
	if run != nil {
		if r.SweepID != run[1] || r.TaskID != run[2] || r.CandidateID != run[3] || r.RunID != run[4] {
			return r, false
		}
	} else if r.SweepID != grade[1] || r.RunID != grade[2] {
		return r, false
	}
	for _, id := range []string{r.TaskID, r.CandidateID} {
		if id != "" && (filepath.Base(id) != id || id == "." || id == ".." || strings.ContainsRune(id, 0)) {
			return r, false
		}
	}
	if r.Attempt < 1 || r.StartedAt.IsZero() || r.FinishedAt.IsZero() || r.FinishedAt.Before(r.StartedAt) {
		return r, false
	}
	r.StartedAt, r.FinishedAt = r.StartedAt.UTC(), r.FinishedAt.UTC()
	// A zone offset can push an otherwise valid year outside JSON time bounds.
	if r.StartedAt.Year() < 0 || r.FinishedAt.Year() > 9999 {
		return r, false
	}
	for _, n := range []*int64{r.InputTokens, r.OutputTokens, r.CacheReadTokens, r.CacheWriteTokens, r.ReasoningTokens} {
		if n != nil && *n < 0 {
			return r, false
		}
	}
	return r, true
}

func (r seatbenchReceipt) invocation(key string) SeatbenchInvocation {
	for _, s := range []*string{&r.Harness, &r.Outcome, &r.AccountingProvider, &r.AccountingStatus, &r.InputConvention} {
		if !seatbenchLabel.MatchString(*s) {
			*s = "unknown"
		}
	}
	for _, part := range strings.Split(r.Model, "/") {
		if !seatbenchLabel.MatchString(part) {
			r.Model = "unknown"
			break
		}
	}
	r.Model = evidenceLabel(r.Model)
	return SeatbenchInvocation{RunKey: key, FallbackOnly: true, seatbenchAccounting: r.seatbenchAccounting}
}

// ReadSeatbenchReceipts reconciles copies before windowing: a different start
// time in a conflicting copy must not make one version win by filtering.
func ReadSeatbenchReceipts(paths []string, since, asOf time.Time, limit int) (*SeatbenchEvidence, []Warning) {
	if len(paths) == 0 {
		return nil, nil
	}
	e := &SeatbenchEvidence{Invocations: []SeatbenchInvocation{}}
	if len(paths) > MaxSeatbenchReceipts {
		return e, []Warning{{Code: "seatbench_too_many", Source: "seatbench", Count: 1}}
	}
	seen := map[string]seatbenchReceipt{}
	conflicts := map[string]bool{}
	invalid := 0
	for _, path := range paths {
		r, ok := readSeatbenchReceipt(path)
		if !ok {
			invalid++
			continue
		}
		key := hashKey(r.SweepID + "\x00" + r.RunID)
		if old, found := seen[key]; found && !reflect.DeepEqual(old, r) {
			conflicts[key] = true
			continue
		}
		seen[key] = r
	}
	for key, r := range seen {
		if conflicts[key] || r.StartedAt.Before(since) || (!asOf.IsZero() && r.StartedAt.After(asOf)) {
			continue
		}
		e.Invocations = append(e.Invocations, r.invocation(key))
	}
	rows := e.Invocations
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].StartedAt.Equal(rows[j].StartedAt) {
			return rows[i].RunKey < rows[j].RunKey
		}
		return rows[i].StartedAt.After(rows[j].StartedAt)
	})
	e.Matched = len(rows)
	if limit > 0 && limit < len(rows) {
		e.Invocations = rows[:limit]
		e.Limited = true
	}
	var warnings []Warning
	if invalid > 0 {
		warnings = append(warnings, Warning{Code: "seatbench_invalid_receipt", Source: "seatbench", Count: invalid})
	}
	if len(conflicts) > 0 {
		warnings = append(warnings, Warning{Code: "seatbench_conflict", Source: "seatbench", Count: len(conflicts)})
	}
	return e, warnings
}
