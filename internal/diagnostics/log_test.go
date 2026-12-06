package diagnostics

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/mschulkind-oss/bedrock-spend/bridge"
)

func TestRotationPrivacyAndSafeErrors(t *testing.T) {
	dir := t.TempDir()
	l, err := Open(dir, Limits{MaxBytes: 600, Backups: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	for i := 0; i < 12; i++ {
		e := ErrorEvent("test.error", errors.New("credential-payload-DO-NOT-LOG"))
		e.Diagnostics = []bridge.Diagnostic{{Code: "bad payload secret", Path: "/private/history.jsonl", Offset: 42}}
		if err = l.Emit(e); err != nil {
			t.Fatal(err)
		}
	}
	files, err := filepath.Glob(filepath.Join(dir, "diagnostics", "events.jsonl*"))
	if err != nil || len(files) != 3 {
		t.Fatal(files, err)
	}
	for _, path := range files {
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != 0600 || info.Size() > 600 {
			t.Fatal(path, info, err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), "credential-payload") || strings.Contains(string(data), "bad payload secret") {
			t.Fatal("payload leaked", string(data))
		}
		for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			if !json.Valid([]byte(line)) {
				t.Fatal("partial record", line)
			}
		}
	}
}

func TestConcurrentIndependentLoggers(t *testing.T) {
	dir := t.TempDir()
	a, err := Open(dir, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := Open(dir, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	var wg sync.WaitGroup
	for _, l := range []*Logger{a, b} {
		wg.Add(1)
		go func(l *Logger) {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				if err := l.Emit(Event{Event: "concurrent.test"}); err != nil {
					t.Error(err)
				}
			}
		}(l)
	}
	wg.Wait()
	data, err := os.ReadFile(filepath.Join(dir, "diagnostics", "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	rows := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(rows) != 40 {
		t.Fatal("lost records", len(rows))
	}
	for _, row := range rows {
		if !json.Valid([]byte(row)) {
			t.Fatal("interleaved JSON", row)
		}
	}
}

func TestRefuseLinkedOrSharedLogFiles(t *testing.T) {
	for _, kind := range []string{"symlink", "hardlink", "shared"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			l, err := Open(dir, Limits{})
			if err != nil {
				t.Fatal(err)
			}
			defer l.Close()
			outside := filepath.Join(t.TempDir(), "outside")
			if err = os.WriteFile(outside, []byte("untouched"), 0600); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "diagnostics", "events.jsonl")
			switch kind {
			case "symlink":
				err = os.Symlink(outside, path)
			case "hardlink":
				err = os.Link(outside, path)
			case "shared":
				err = os.WriteFile(path, []byte("untouched"), 0644)
			}
			if err != nil {
				t.Fatal(err)
			}
			if err = l.Emit(Event{Event: "must.reject"}); err == nil {
				t.Fatal("unsafe log accepted")
			}
			data, _ := os.ReadFile(outside)
			if string(data) != "untouched" {
				t.Fatal("external target changed")
			}
		})
	}
}

func TestWriteFailureIsVisibleWithoutPayload(t *testing.T) {
	l, err := Open(t.TempDir(), Limits{})
	if err != nil {
		t.Fatal(err)
	}
	if err = l.Close(); err != nil {
		t.Fatal(err)
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	old := os.Stderr
	os.Stderr = w
	defer func() { os.Stderr = old; w.Close() }()
	err = l.Emit(Event{Event: "private-payload-do-not-print"})
	w.Close()
	data, readErr := io.ReadAll(r)
	if err == nil || readErr != nil || !strings.Contains(string(data), "diagnostic log write unavailable") || strings.Contains(string(data), "private-payload") {
		t.Fatalf("invisible or unsafe log failure: %v, %v, %q", err, readErr, data)
	}
}

func TestTraceContainsOnlyOperationalMetadata(t *testing.T) {
	dir := t.TempDir()
	l, err := Open(dir, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	l.Trace(bridge.TraceEvent{Event: "batch.finished", Err: errors.New("raw-token-secret"), Stats: &bridge.ScanStats{BytesRead: 12, PhaseDurations: map[string]float64{"parse": 1}, Warnings: []bridge.Diagnostic{{Code: "unreadable-directory", Path: "/source/private", Count: 1}}}, State: &bridge.UpdateState{Phase: "failed", FilesPending: 42}})
	data, err := os.ReadFile(filepath.Join(dir, "diagnostics", "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"bytesRead", "durationsMs", "/source/private", "filesPending"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("missing %s in %s", want, data)
		}
	}
	if strings.Contains(string(data), "raw-token-secret") {
		t.Fatal("error body leaked")
	}
}
