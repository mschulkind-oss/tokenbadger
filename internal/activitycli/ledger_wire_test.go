package activitycli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/collector"
	config "github.com/mschulkind-oss/tokenbadger/internal/config"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/price"
)

func setupWireTestProfile(t *testing.T) (profilePath, stateDir string) {
	t.Helper()
	dir := t.TempDir()
	stateDir = filepath.Join(dir, "state")
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	profilePath = filepath.Join(dir, "profile.json")
	p := config.Profile{
		Version:         1,
		StateDir:        stateDir,
		Timezone:        "UTC",
		Workspaces:      []string{},
		SourceRoots:     []string{},
		CollectionPaths: []string{},
		NativeRoots:     map[string][]string{},
	}
	if err := config.Save(profilePath, p); err != nil {
		t.Fatal(err)
	}
	return profilePath, stateDir
}

func TestLedgerWireIngestDefaultAndExplicitFile(t *testing.T) {
	ctx := context.Background()
	profilePath, stateDir := setupWireTestProfile(t)
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

	// 1. Default file absent -> exit 0 with missing: true.
	var out, errBuf bytes.Buffer
	err := ledgerCommand(ctx, []string{"wire", "ingest", "--profile", profilePath, "--json"}, &out, &errBuf)
	if err != nil {
		t.Fatalf("default missing file failed: %v", err)
	}
	var rep wireIngestReport
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("decode json: %v (%s)", err, out.String())
	}
	if !rep.Missing || rep.Ingested != 0 || rep.UnloggedTotal != 0 {
		t.Fatalf("unexpected missing report: %+v", rep)
	}

	// 2. Explicit --file absent -> exit 1.
	out.Reset()
	errBuf.Reset()
	missingExplicit := filepath.Join(t.TempDir(), "does-not-exist.jsonl")
	err = ledgerCommand(ctx, []string{"wire", "ingest", "--profile", profilePath, "--file", missingExplicit}, &out, &errBuf)
	var ee exitError
	if !errors.As(err, &ee) || ee.Code != exitFailure {
		t.Fatalf("expected exitFailure for missing explicit --file, got %v", err)
	}

	// 3. Write default <state_dir>/wire-usage.jsonl with 1 valid + 1 forbidden + 1 malformed line.
	defaultWire := filepath.Join(stateDir, wireUsageFileName)
	atMS := now.Add(-1 * time.Hour).UnixMilli()
	line1 := fmt.Sprintf(`{"schema_version":1,"at_ms":%d,"provider":"anthropic","model":"claude-sonnet-4-5","request_id":"req_1","input_tokens":100,"output_tokens":20,"timing_grain":"ebpf_wire","agent":"pi"}`, atMS)
	forbiddenLine := fmt.Sprintf(`{"schema_version":1,"at_ms":%d,"provider":"anthropic","model":"claude-sonnet-4-5","input_tokens":10,"output_tokens":5,"authorization":"Bearer SECRET_CANARY_XYZ"}`, atMS+1)
	malformedLine := `{"schema_version":1,"at_ms":0,"provider":"anthropic","model":"claude-sonnet-4-5"}`
	if err := os.WriteFile(defaultWire, []byte(line1+"\n"+forbiddenLine+"\n"+malformedLine+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	out.Reset()
	err = ledgerCommand(ctx, []string{"wire", "ingest", "--profile", profilePath, "--json"}, &out, &errBuf)
	if err != nil {
		t.Fatalf("default ingest failed: %v", err)
	}
	if strings.Contains(out.String(), "SECRET_CANARY_XYZ") || strings.Contains(errBuf.String(), "SECRET_CANARY_XYZ") {
		t.Fatalf("raw forbidden payload leaked to output")
	}
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("decode json: %v", err)
	}
	if rep.Missing || rep.Ingested != 1 || rep.SkippedForbidden != 1 || rep.SkippedMalformed != 1 || rep.UnloggedTotal != 1 {
		t.Fatalf("unexpected ingest report: %+v", rep)
	}

	// 4. Manual --file import must not overwrite the default cursor.
	manualFile := filepath.Join(t.TempDir(), "manual.jsonl")
	lineManual := fmt.Sprintf(`{"schema_version":1,"at_ms":%d,"provider":"openai","model":"gpt-4o","request_id":"req_manual","input_tokens":50,"output_tokens":10,"timing_grain":"ebpf_wire","agent":"codex"}`, atMS+2000)
	if err := os.WriteFile(manualFile, []byte(lineManual+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := ledgerCommand(ctx, []string{"wire", "ingest", "--profile", profilePath, "--file", manualFile, "--json"}, &out, &errBuf); err != nil {
		t.Fatalf("manual ingest failed: %v", err)
	}
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("decode manual json: %v", err)
	}
	if rep.Ingested != 1 || rep.File != filepath.Clean(manualFile) {
		t.Fatalf("unexpected manual report: %+v", rep)
	}

	// Append a second line to default wire-usage.jsonl; default ingest should pick up only that 1 new line.
	line2 := fmt.Sprintf(`{"schema_version":1,"at_ms":%d,"provider":"anthropic","model":"claude-sonnet-4-5","request_id":"req_2","input_tokens":200,"output_tokens":40,"timing_grain":"ebpf_wire","agent":"pi"}`, atMS+3000)
	f, err := os.OpenFile(defaultWire, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(line2 + "\n"); err != nil {
		f.Close()
		t.Fatal(err)
	}
	f.Close()

	out.Reset()
	if err := ledgerCommand(ctx, []string{"wire", "ingest", "--profile", profilePath, "--json"}, &out, &errBuf); err != nil {
		t.Fatalf("second default ingest failed: %v", err)
	}
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("decode second default json: %v", err)
	}
	if rep.Ingested != 1 || rep.Duplicates != 0 || rep.SkippedForbidden != 0 || rep.UnloggedTotal != 3 {
		t.Fatalf("default cursor was clobbered or mis-tracked: %+v", rep)
	}

	// 5. Writer lock held -> exitBusy (4).
	release, err := config.HoldWriter(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	out.Reset()
	err = ledgerCommand(ctx, []string{"wire", "ingest", "--profile", profilePath}, &out, &errBuf)
	if !errors.As(err, &ee) || ee.Code != exitBusy {
		t.Fatalf("expected exitBusy (4), got %v", err)
	}
}

func TestLedgerWireStatus(t *testing.T) {
	ctx := context.Background()
	profilePath, stateDir := setupWireTestProfile(t)
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

	env := defaultLedgerEnv()
	env.now = func() time.Time { return now }

	// 1. Negative --days -> exitUsage (2).
	var out, errBuf bytes.Buffer
	err := runLedger(ctx, env, []string{"wire", "status", "--profile", profilePath, "--days", "-1"}, &out, &errBuf)
	var ee exitError
	if !errors.As(err, &ee) || ee.Code != exitUsage {
		t.Fatalf("expected exitUsage for negative --days, got %v", err)
	}

	// 2. Missing ledger -> exit 0 with empty summary and honest empty-window message.
	err = runLedger(ctx, env, []string{"wire", "status", "--profile", profilePath, "--days", "7"}, &out, &errBuf)
	if err != nil {
		t.Fatalf("missing ledger status failed: %v", err)
	}
	if !strings.Contains(out.String(), "no wire events observed in window") {
		t.Fatalf("expected honest empty-window message, got: %q", out.String())
	}

	// 3. Ingest an event and verify status --json works even while writer lock is held.
	defaultWire := filepath.Join(stateDir, wireUsageFileName)
	atMS := now.Add(-2 * time.Hour).UnixMilli()
	line := fmt.Sprintf(`{"schema_version":1,"at_ms":%d,"provider":"anthropic","model":"claude-sonnet-4-5","request_id":"req_s1","input_tokens":1000,"output_tokens":200,"timing_grain":"ebpf_wire","agent":"claude"}`, atMS)
	if err := os.WriteFile(defaultWire, []byte(line+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runLedger(ctx, env, []string{"wire", "ingest", "--profile", profilePath}, &out, &errBuf); err != nil {
		t.Fatalf("ingest failed: %v", err)
	}

	release, err := config.HoldWriter(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	out.Reset()
	if err := runLedger(ctx, env, []string{"wire", "status", "--profile", profilePath, "--days", "7", "--json"}, &out, &errBuf); err != nil {
		t.Fatalf("status while writer locked failed: %v", err)
	}
	var summary ledger.WireCoverageSummary
	if err := json.Unmarshal(out.Bytes(), &summary); err != nil {
		t.Fatalf("decode status json: %v (%s)", err, out.String())
	}
	if summary.Total != 1 || summary.Unlogged != 1 || summary.Matched != 0 {
		t.Fatalf("unexpected summary: %+v", summary)
	}
	if len(summary.ByAgent) != 1 || summary.ByAgent[0].Key != "claude" {
		t.Fatalf("unexpected by_agent: %+v", summary.ByAgent)
	}
}

func TestStartLedgerWireAutoIngest(t *testing.T) {
	ctx := context.Background()
	_, stateDir := setupWireTestProfile(t)
	wirePath := filepath.Join(stateDir, wireUsageFileName)
	now := time.Now()
	line := fmt.Sprintf(`{"schema_version":1,"at_ms":%d,"provider":"anthropic","model":"claude-sonnet-4-5","request_id":"req_auto1","input_tokens":100,"output_tokens":25,"timing_grain":"ebpf_wire","agent":"pi"}`, now.Add(-time.Minute).UnixMilli())
	if err := os.WriteFile(wirePath, []byte(line+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	emptyInv := func() collector.DiscoverySnapshot { return collector.DiscoverySnapshot{} }

	// When holdErr != nil (writer busy), startLedger must NOT open store or ingest.
	rBusy, phase, stopBusy := startLedger(ctx, stateDir, config.ErrWriterBusy, emptyInv)
	if phase != reasonElsewhere || rBusy == nil {
		t.Fatalf("expected reasonElsewhere, got %q", phase)
	}
	stopBusy()

	// When holdErr == nil, startLedger ingests wire-usage.jsonl on startup.
	r, phase, stop := startLedger(ctx, stateDir, nil, emptyInv)
	if phase != ledgerPhaseReady || r == nil {
		t.Fatalf("expected ready, got %q", phase)
	}
	defer stop()

	cat, err := price.Load(nil)
	if err != nil {
		t.Fatal(err)
	}
	awaitLedger(t, 5*time.Second, "startup wire auto-ingest", func() bool {
		rd, err := ledger.OpenReadOnly(ctx, stateDir, cat)
		if err != nil {
			return false
		}
		defer rd.Close()
		s, err := rd.WireCoverageSummary(ctx, 0, 0)
		return err == nil && s.Total == 1
	})

	// Also verify periodic loop picks up newly appended lines.
	store, err := ledger.Open(ctx, stateDir, cat)
	if err != nil {
		stop()
		t.Fatal(err)
	}
	_ = store.Close()

	// Stop startLedger first so we can drive runWireIngestLoop with a fast tick.
	stop()
	store, err = ledger.Open(ctx, stateDir, cat)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	loopCtx, cancel := context.WithCancel(ctx)
	loopDone := make(chan struct{})
	go func() {
		defer close(loopDone)
		runWireIngestLoop(loopCtx, store, wirePath, 15*time.Millisecond)
	}()

	line2 := fmt.Sprintf(`{"schema_version":1,"at_ms":%d,"provider":"openai","model":"gpt-4o","request_id":"req_auto2","input_tokens":50,"output_tokens":10,"timing_grain":"ebpf_wire","agent":"codex"}`, now.UnixMilli())
	f, err := os.OpenFile(wirePath, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		cancel()
		<-loopDone
		t.Fatal(err)
	}
	_, _ = f.WriteString(line2 + "\n")
	_ = f.Close()

	awaitLedger(t, 3*time.Second, "periodic wire auto-ingest", func() bool {
		s, err := store.WireCoverageSummary(ctx, 0, 0)
		return err == nil && s.Total == 2
	})
	cancel()
	<-loopDone
}

func TestRenderWireStatus_TranscriptCoverageAndDrift(t *testing.T) {
	var buf bytes.Buffer
	s := ledger.WireCoverageSummary{
		Total:               10,
		Matched:             7,
		MatchedRequestID:    5,
		MatchedHeuristic:    2,
		Unlogged:            3,
		CoveragePct:         70.0,
		UnloggedUSD:         0.1234,
		TranscriptTotal:     10,
		TranscriptCaptured:  7,
		TranscriptMissed:    3,
		WireCapturePct:      70.0,
		TranscriptMissedUSD: 0.4567,
		MissedByHarness: []ledger.TranscriptWireBreakdown{
			{Key: "pi", Total: 6, Captured: 4, Missed: 2, MissedUSD: 0.3000},
		},
		MissedByProvider: []ledger.TranscriptWireBreakdown{
			{Key: "anthropic", Total: 6, Captured: 4, Missed: 2, MissedUSD: 0.3000},
		},
		MissedByModel: []ledger.TranscriptWireBreakdown{
			{Key: "claude-sonnet-4-5", Total: 6, Captured: 4, Missed: 2, MissedUSD: 0.3000},
		},
		TokenDriftCount:    1,
		TokenDriftMaxDelta: 45,
		TokenDriftSamples: []ledger.WireTokenDriftSample{
			{
				EventID:        "w-1",
				Model:          "claude-sonnet-4-5",
				Harness:        "pi",
				MatchMethod:    "request_id",
				InputDelta:     25,
				OutputDelta:    20,
				TotalDelta:     45,
				MaxRelDriftPct: 20.0,
			},
		},
	}
	if err := renderWireStatus(&buf, s, 7); err != nil {
		t.Fatalf("renderWireStatus: %v", err)
	}
	got := buf.String()
	for _, want := range []string{
		"Transcript -> wire capture (last 7 days):",
		"total 10  captured 7  missed 3  wire_capture 70.0%  missed_usd $0.4567",
		"By harness:",
		"Matched-pair token drift (last 7 days):",
		"matched 7  drifted 1  max_delta 45",
		"in_delta=25 out_delta=20 max_drift=20.0%",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("renderWireStatus missing %q in:\n%s", want, got)
		}
	}
}
