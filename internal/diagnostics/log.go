// Package diagnostics writes bounded private operational metadata, never payloads.
package diagnostics

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mschulkind-oss/bedrock-spend/bridge"
	config "github.com/mschulkind-oss/tokenbadger/internal/discovery"
	"golang.org/x/sys/unix"
)

const DefaultMaxBytes = 8 << 20
const DefaultBackups = 7

type Limits struct {
	MaxBytes int64
	Backups  int
}
type Progress struct {
	Phase          string `json:"phase"`
	Complete       bool   `json:"complete"`
	FilesCompleted int64  `json:"filesCompleted"`
	FilesPending   int64  `json:"filesPending"`
	BytesCommitted int64  `json:"bytesCommitted"`
}
type Process struct {
	CPUUserSeconds   *float64 `json:"cpuUserSeconds"`
	CPUSystemSeconds *float64 `json:"cpuSystemSeconds"`
	CPUPercent       *float64 `json:"cpuPercent"`
	RSSBytes         *int64   `json:"rssBytes"`
	ReadBytes        *int64   `json:"readBytes"`
	WriteBytes       *int64   `json:"writeBytes"`
	Goroutines       *int     `json:"goroutines"`
	OpenFDs          *int     `json:"openFds"`
}
type Event struct {
	At                 time.Time           `json:"at"`
	RunID              string              `json:"runId"`
	PID                int                 `json:"pid"`
	Event              string              `json:"event"`
	Timezone           string              `json:"timezone,omitempty"`
	QuotaStatus        string              `json:"quotaStatus,omitempty"`
	SourceRoots        []string            `json:"sourceRoots,omitempty"`
	Collections        []string            `json:"collections,omitempty"`
	NativeRoots        map[string][]string `json:"nativeRoots,omitempty"`
	Phase              string              `json:"phase,omitempty"`
	Path               string              `json:"path,omitempty"`
	Cursor             int64               `json:"cursor,omitempty"`
	Size               int64               `json:"size,omitempty"`
	DurationMS         int64               `json:"durationMs,omitempty"`
	ErrorClass         string              `json:"errorClass,omitempty"`
	ErrorType          string              `json:"errorType,omitempty"`
	ErrorCode          int                 `json:"errorCode,omitempty"`
	Workspaces         int                 `json:"workspaces,omitempty"`
	Progress           *Progress           `json:"progress,omitempty"`
	Process            *Process            `json:"process,omitempty"`
	Diagnostics        []bridge.Diagnostic `json:"diagnostics,omitempty"`
	DiagnosticsOmitted int                 `json:"diagnosticsOmitted,omitempty"`
	Counters           map[string]int64    `json:"counters,omitempty"`
	DurationsMS        map[string]float64  `json:"durationsMs,omitempty"`
}
type Logger struct {
	mu         sync.Mutex
	dir, runID string
	lock       *os.File
	limits     Limits
}

// Open is called only after source/state placement validation, never by cached reads.
func Open(stateDir string, limits Limits) (*Logger, error) {
	dir := filepath.Join(stateDir, "diagnostics")
	if err := config.EnsureState(dir); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "writer.lock")
	if err := config.SafePath(path, false); err != nil {
		return nil, err
	}
	fd, err := unix.Open(path, unix.O_CREAT|unix.O_RDWR|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	if limits.MaxBytes <= 0 {
		limits.MaxBytes = DefaultMaxBytes
	}
	if limits.Backups <= 0 {
		limits.Backups = DefaultBackups
	}
	var id [12]byte
	if _, err = rand.Read(id[:]); err != nil {
		unix.Close(fd)
		return nil, err
	}
	return &Logger{dir: dir, runID: hex.EncodeToString(id[:]), lock: os.NewFile(uintptr(fd), path), limits: limits}, nil
}

var codePattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,95}$`)

func (l *Logger) Emit(event Event) (resultErr error) {
	if l == nil {
		return nil
	}
	defer func() {
		if resultErr != nil {
			fmt.Fprintln(os.Stderr, "agent-activity: diagnostic log write unavailable ("+ErrorEvent("", resultErr).ErrorClass+")")
		}
	}()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.lock == nil {
		return errors.New("diagnostic logger closed")
	}
	event.At, event.RunID, event.PID = time.Now().UTC(), l.runID, os.Getpid()
	// Prefer actionable unreadability diagnostics over large repeated parse warnings.
	event.Diagnostics = slices.Clone(event.Diagnostics)
	slices.SortStableFunc(event.Diagnostics, func(a, b bridge.Diagnostic) int {
		rank := func(code string) int {
			if strings.Contains(code, "unreadable") || strings.Contains(code, "source-changed") || code == "missing-root" || code == "update-failed" {
				return 0
			}
			return 1
		}
		return rank(a.Code) - rank(b.Code)
	})
	if len(event.Diagnostics) > 64 {
		event.DiagnosticsOmitted = len(event.Diagnostics) - 64
		event.Diagnostics = event.Diagnostics[:64]
	}
	for i := range event.Diagnostics {
		d := &event.Diagnostics[i]
		if !codePattern.MatchString(d.Code) {
			d.Code = "source-warning"
		}
		if len(d.Path) > 2048 {
			d.Path = d.Path[:2048]
		}
	}
	data, err := json.Marshal(event)
	if err != nil {
		return err
	}
	if len(data) > 256<<10 || int64(len(data)+1) > l.limits.MaxBytes {
		return errors.New("diagnostic record exceeds limit")
	}
	data = append(data, '\n')
	if err = unix.Flock(int(l.lock.Fd()), unix.LOCK_EX); err != nil {
		return err
	}
	defer unix.Flock(int(l.lock.Fd()), unix.LOCK_UN)
	path := filepath.Join(l.dir, "events.jsonl")
	for i := 0; i <= l.limits.Backups; i++ {
		p := path
		if i > 0 {
			p = fmt.Sprintf("%s.%d", path, i)
		}
		if err = config.SafePath(p, false); err != nil {
			return err
		}
	}
	if info, statErr := os.Stat(path); statErr == nil && info.Size()+int64(len(data)) > l.limits.MaxBytes {
		for i := l.limits.Backups; i >= 1; i-- {
			old := path
			if i > 1 {
				old = fmt.Sprintf("%s.%d", path, i-1)
			}
			if err = os.Rename(old, fmt.Sprintf("%s.%d", path, i)); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
	} else if statErr != nil && !os.IsNotExist(statErr) {
		return statErr
	}
	fd, err := unix.Open(path, unix.O_CREAT|unix.O_WRONLY|unix.O_APPEND|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(fd), path)
	_, writeErr := f.Write(data)
	// Writes are unbuffered. Sync at error/batch/lifecycle/heartbeat boundaries,
	// not every phase transition: diagnostics must not dominate ingestion IO.
	if writeErr == nil && (event.ErrorClass != "" || event.Event == "engine.batch.finished" || strings.HasPrefix(event.Event, "serve.")) {
		writeErr = f.Sync()
	}
	closeErr := f.Close()
	return errors.Join(writeErr, closeErr)
}

func ErrorEvent(name string, err error) Event {
	e := Event{Event: name}
	if err == nil {
		return e
	}
	e.ErrorType = fmt.Sprintf("%T", err)
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		e.ErrorClass = "deadline-exceeded"
	case errors.Is(err, context.Canceled):
		e.ErrorClass = "canceled"
	case errors.Is(err, os.ErrPermission):
		e.ErrorClass = "permission-denied"
	case errors.Is(err, os.ErrNotExist):
		e.ErrorClass = "not-found"
	case errors.Is(err, config.ErrWriterBusy):
		e.ErrorClass = "writer-busy"
	default:
		e.ErrorClass = "operation-failed"
	}
	var pe *os.PathError
	if errors.As(err, &pe) {
		e.Path = pe.Path
	}
	var coded interface{ Code() int }
	if errors.As(err, &coded) {
		e.ErrorCode = coded.Code()
	}
	return e
}

func (l *Logger) Trace(trace bridge.TraceEvent) { l.TraceCounters(trace, nil) }

// TraceCounters is Trace with additional named counters on the emitted event.
func (l *Logger) TraceCounters(trace bridge.TraceEvent, extra map[string]int64) {
	name := "engine." + trace.Event
	if strings.HasPrefix(trace.Event, "usage.") || strings.HasPrefix(trace.Event, "discovery.") || strings.HasPrefix(trace.Event, "projection.") || strings.HasPrefix(trace.Event, "writer-lock.") {
		name = trace.Event
	}
	e := ErrorEvent(name, trace.Err)
	e.Phase, e.Cursor, e.Size, e.DurationMS = trace.Phase, trace.Cursor, trace.Size, trace.DurationMS
	if trace.Path != "" {
		e.Path = trace.Path
	}
	if s := trace.State; s != nil {
		e.Progress = &Progress{Phase: s.Phase, Complete: s.Complete, FilesCompleted: s.FilesCompleted, FilesPending: s.FilesPending, BytesCommitted: s.BytesCommitted}
		e.Diagnostics = append(e.Diagnostics, s.Diagnostics...)
	}
	if s := trace.Stats; s != nil {
		e.Diagnostics = append(e.Diagnostics, s.Warnings...)
		e.Counters = map[string]int64{"filesOpened": int64(s.FilesOpened), "filesScanned": int64(s.FilesScanned), "bytesRead": s.BytesRead, "linesRead": int64(s.LinesRead), "requestsReselected": int64(s.RequestsReselected), "requestsRepriced": int64(s.RequestsRepriced), "discoveryDirsRead": int64(s.DiscoveryDirsRead), "observationsDecoded": int64(s.ObservationsDecoded)}
		if m := s.ClaudeMetadataScan; m != nil {
			e.Counters["metadataFilesOpened"] = int64(m.FilesOpened)
			e.Counters["metadataBytesRead"] = m.BytesRead
		}
		e.DurationsMS = s.PhaseDurations
	}
	for k, v := range extra {
		if e.Counters == nil {
			e.Counters = map[string]int64{}
		}
		e.Counters[k] = v
	}
	_ = l.Emit(e)
}

func (l *Logger) Close() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.lock == nil {
		return nil
	}
	err := l.lock.Close()
	l.lock = nil
	return err
}
