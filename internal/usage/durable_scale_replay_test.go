package usage

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mschulkind-oss/bedrock-spend/bridge"
	"github.com/mschulkind-oss/tokenbadger/internal/collector"
	config "github.com/mschulkind-oss/tokenbadger/internal/discovery"
	_ "modernc.org/sqlite"
)

// TestDurableStartSyntheticLifecycleReplay exercises public Start with a
// bounded synthetic fixture. Set AGENT_ACTIVITY_REPLAY_4X_SYNTHETIC=1 for its
// explicitly opt-in fourfold synthetic variant; neither mode is retained-host-scale evidence.
func TestDurableStartSyntheticLifecycleReplay(t *testing.T) {
	root, roots := workspace(t)
	stateDir := filepath.Join(t.TempDir(), "owned")
	database := filepath.Join(stateDir, "usage.sqlite")
	multiplier := 1
	if os.Getenv("AGENT_ACTIVITY_REPLAY_4X_SYNTHETIC") == "1" {
		multiplier = 4
	}
	nonTargetClaude := 12 * multiplier
	piFiles := 8 * multiplier
	unrelatedDirs := 48 * multiplier
	targetPath := filepath.Join(root, ".yolo/home/claude/projects/retained-target.jsonl")
	healthyPath := filepath.Join(root, ".yolo/home/pi/agent/sessions/healthy.jsonl")
	newHistoryPath := filepath.Join(root, ".yolo/home/claude/projects/nested/late-discovery.jsonl")

	claudeRows := make([]map[string]any, 0, nonTargetClaude*6+32)
	for i := 0; i < 64; i++ {
		claudeRows = append(claudeRows, claude(fmt.Sprintf("target-old-%03d", i), fmt.Sprintf("target-old-req-%03d", i), 2))
	}
	writeRows(t, targetPath, claudeRows...)
	for i := 0; i < nonTargetClaude; i++ {
		rows := make([]map[string]any, 0, 7)
		for j := 0; j < 6; j++ {
			row := claude(fmt.Sprintf("claude-%03d-%03d", i, j), fmt.Sprintf("claude-req-%03d-%03d", i, j), 3)
			rows = append(rows, row)
			if j == 0 {
				// An exact duplicate response must not inflate retained totals.
				rows = append(rows, row)
			}
		}
		writeRows(t, filepath.Join(root, fmt.Sprintf(".yolo/home/claude/projects/session-%03d/history.jsonl", i)), rows...)
	}
	for i := 0; i < piFiles; i++ {
		path := filepath.Join(root, fmt.Sprintf(".yolo/home/pi/agent/sessions/session-%03d.jsonl", i))
		writeRows(t, path,
			map[string]any{"type": "session", "version": 3, "id": fmt.Sprintf("pi-session-%03d", i), "cwd": root, "parentSession": ""},
			map[string]any{"type": "message", "id": fmt.Sprintf("pi-message-%03d", i), "timestamp": "2026-10-08T12:00:00Z", "message": map[string]any{"role": "assistant", "provider": "amazon-bedrock", "model": "global.openai.gpt-6.1-sol", "usage": map[string]any{"input": 2, "output": 5, "cacheRead": 0, "cacheWrite": 0}}},
		)
	}
	writeRows(t, healthyPath,
		map[string]any{"type": "session", "version": 3, "id": "healthy-session", "cwd": root, "parentSession": ""},
		map[string]any{"type": "message", "id": "healthy-old", "timestamp": "2026-10-08T12:00:00Z", "message": map[string]any{"role": "assistant", "provider": "amazon-bedrock", "model": "global.openai.gpt-6.1-sol", "usage": map[string]any{"input": 2, "output": 4, "cacheRead": 0, "cacheWrite": 0}}},
	)
	for i := 0; i < unrelatedDirs; i++ {
		dir := filepath.Join(root, fmt.Sprintf(".yolo/home/claude/projects/unrelated-cache-%04d/nested", i))
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "not-a-session.txt"), []byte("unrelated synthetic directory cache entry\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	legacy, err := os.ReadFile("../../engines/bedrock-spend/internal/spend/testdata/legacy-metadata-emitted.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	genericV1, err := genericizeMetadata(legacy)
	if err != nil {
		t.Fatal(err)
	}
	genericV2, err := os.ReadFile("../../engines/bedrock-spend/internal/spend/testdata/cloud-v2-emitted.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	legacyPath := filepath.Join(root, ".yolo/home/claude/projects/.bedrock-spend/claude-v1/legacy.jsonl")
	genericV1Path := filepath.Join(root, ".yolo/home/claude/projects/.cloud-usage/claude-v1/generic.jsonl")
	genericV2Path := filepath.Join(root, ".yolo/home/claude/projects/.cloud-usage/claude-v2/generic.jsonl")
	for path, content := range map[string][]byte{legacyPath: legacy, genericV1Path: genericV1, genericV2Path: genericV2} {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, content, 0600); err != nil {
			t.Fatal(err)
		}
	}

	now := func() time.Time { return time.Date(2026, 10, 10, 15, 0, 0, 0, time.UTC) }
	options := Options{
		Database: database, Interval: time.Hour, InitialTimeout: 2 * time.Minute,
		Batch: bridge.AdvanceOptions{MaxLines: 32, MaxBytes: 1 << 20}, Now: now,
	}
	initialSourceTree := sourceTreeSnapshot(t, root)
	unlockInitial, err := config.Lock(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	release := make(chan struct{})
	options.OnTrace = func(event bridge.TraceEvent) {
		if event.Event == "writer-lock.started" {
			close(started)
			<-release
		}
	}
	var initialService *Service
	t.Cleanup(func() {
		if initialService != nil {
			_ = initialService.Close()
		}
	})
	initialService = Start(context.Background(), roots, options)
	service := initialService
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		unlockInitial()
		close(release)
		_ = service.Close()
		t.Fatal("durable startup did not reach its writer boundary")
	}
	if loading := snapshotJSONForTest(t, service); loading.Status != "loading" {
		unlockInitial()
		close(release)
		_ = service.Close()
		t.Fatalf("fresh production Start did not publish loading state: %s", loading.Status)
	}
	unlockInitial()
	close(release)
	options.OnTrace = nil
	baseline := awaitWithin(t, service, 90*time.Second, func(s Snapshot) bool {
		return s.Status == "ready" || s.Status == "failed" || s.Status == "unavailable"
	})
	if baseline.Status != "ready" {
		_ = service.Close()
		t.Fatalf("initial production Start did not publish ready retained report: status=%s diagnostics=%v", baseline.Status, baseline.Diagnostics)
	}
	baselineEvents := int64(64 + nonTargetClaude*6 + piFiles + 1)
	baselineInput := baselineEvents * 2
	baselineOutput := int64(64*2 + nonTargetClaude*6*3 + piFiles*5 + 4)
	assertReplayTotals(t, baseline, baselineEvents, baselineInput, baselineOutput)
	baselineEvidence := retainedEvidenceByID(t, database, root, targetPath)
	baselineState := cacheState(t, database)
	if !baselineState.Complete || baselineState.BytesCommitted == 0 {
		t.Fatalf("initial accounting did not commit complete source bytes: %+v", baselineState)
	}
	targetCursorBefore, targetSizeBefore := sourceCursor(t, database, targetPath)
	healthyCursorBefore, healthySizeBefore := sourceCursor(t, database, healthyPath)
	if targetCursorBefore != targetSizeBefore || healthyCursorBefore != healthySizeBefore {
		t.Fatalf("retained fixture was not fully committed before replacement: target=%d/%d healthy=%d/%d", targetCursorBefore, targetSizeBefore, healthyCursorBefore, healthySizeBefore)
	}
	_ = service.Close()
	assertSourceTreeUnchanged(t, root, initialSourceTree)

	// Change the retained target. The healthy append and newly discovered nested
	// source are intentional fixture mutations performed during replacement.
	newTargetRows := make([]map[string]any, 96)
	for i := range newTargetRows {
		newTargetRows[i] = claude(fmt.Sprintf("target-new-%03d", i), fmt.Sprintf("target-new-req-%03d", i), 7)
	}
	writeRows(t, targetPath, newTargetRows...)
	ctx, cancel := context.WithCancel(context.Background())
	mutation := make(chan error, 1)
	postCommit := make(chan bridge.UpdateState, 1)
	releasePostCommit := make(chan struct{})
	var intentionalSourceTree map[string][32]byte
	var mutateOnce sync.Once
	var pauseOnce sync.Once
	options.Batch.MaxLines = 8
	options.OnTrace = func(event bridge.TraceEvent) {
		if event.Event != "phase.started" || event.Phase != "replacement" {
			return
		}
		mutateOnce.Do(func() {
			f, err := os.OpenFile(healthyPath, os.O_APPEND|os.O_WRONLY, 0600)
			if err == nil {
				row, _ := json.Marshal(map[string]any{"type": "message", "id": "healthy-during-replacement", "timestamp": "2026-10-08T12:00:00Z", "message": map[string]any{"role": "assistant", "provider": "amazon-bedrock", "model": "global.openai.gpt-6.1-sol", "usage": map[string]any{"input": 2, "output": 9, "cacheRead": 0, "cacheWrite": 0}}})
				_, err = f.Write(append(row, '\n'))
				closeErr := f.Close()
				if err == nil {
					err = closeErr
				}
			}
			if err == nil {
				err = writeOneRow(newHistoryPath, claude("late-discovered", "late-discovered-request", 11))
			}
			if err == nil {
				intentionalSourceTree, err = captureSourceTree(root)
			}
			mutation <- err
		})
	}
	options.OnProgress = func(state bridge.UpdateState) {
		if state.BytesCommitted <= baselineState.BytesCommitted || state.Complete {
			return
		}
		pauseOnce.Do(func() {
			postCommit <- state
			<-releasePostCommit
		})
	}
	service = Start(ctx, roots, options)
	var interrupted bridge.UpdateState
	select {
	case interrupted = <-postCommit:
	case <-time.After(90 * time.Second):
		cancel()
		close(releasePostCommit)
		_ = service.Close()
		t.Fatal("no post-commit callback showed new source-byte progress")
	}
	select {
	case err := <-mutation:
		if err != nil {
			cancel()
			close(releasePostCommit)
			_ = service.Close()
			t.Fatalf("mutate healthy source during replacement: %v", err)
		}
	case <-time.After(10 * time.Second):
		cancel()
		close(releasePostCommit)
		_ = service.Close()
		t.Fatal("replacement did not perform its coordinated healthy-source mutation")
	}
	if intentionalSourceTree == nil {
		cancel()
		close(releasePostCommit)
		_ = service.Close()
		t.Fatal("replacement trace did not capture the source tree after intentional fixture mutations")
	}
	jobAtBoundary, activeAtBoundary, publicationAtBoundary, persistedAtBoundary, err := readCommittedReplacement(database)
	if err != nil || !activeAtBoundary || publicationAtBoundary != 1 || jobAtBoundary.Phase == "prepare" || jobAtBoundary.Source.Cursor <= 0 || jobAtBoundary.Source.Cursor > jobAtBoundary.Source.Meta.Size || interrupted.Complete || interrupted.BytesCommitted <= baselineState.BytesCommitted || persistedAtBoundary.BytesCommitted != interrupted.BytesCommitted {
		cancel()
		close(releasePostCommit)
		_ = service.Close()
		t.Fatalf("post-commit boundary did not capture staged replacement progress: callback=%+v job=%+v active=%t publication=%d persisted=%+v err=%v", interrupted, jobAtBoundary, activeAtBoundary, publicationAtBoundary, persistedAtBoundary, err)
	}
	retained := snapshotJSONForTest(t, service)
	if retained.Status == "ready" || retained.Windows == nil || retained.Windows.AllTime.Observed.Events != baselineEvents || retained.Windows.AllTime.Observed.Tokens.Output == nil || *retained.Windows.AllTime.Observed.Tokens.Output != baselineOutput {
		cancel()
		close(releasePostCommit)
		_ = service.Close()
		t.Fatalf("replacement progress did not preserve the previous useful projection: %+v", retained)
	}
	cancel()
	close(releasePostCommit)
	if err := service.Close(); err != nil {
		t.Fatal(err)
	}
	assertSourceTreeUnchanged(t, root, intentionalSourceTree)
	jobAfterClose, activeAfterClose, publicationAfterClose, persistedAfterClose, err := readCommittedReplacement(database)
	if err != nil || !activeAfterClose || publicationAfterClose != 1 || !sameReplacementPosition(jobAtBoundary, jobAfterClose) || persistedAfterClose.BytesCommitted != interrupted.BytesCommitted || persistedAfterClose.Complete {
		t.Fatalf("Close did not preserve the unfinished committed replacement job: before=%+v after=%+v active=%t publication=%d state=%+v err=%v", jobAtBoundary, jobAfterClose, activeAfterClose, publicationAfterClose, persistedAfterClose, err)
	}
	retainedAfterClose, _, err := ReadReport(context.Background(), roots, Options{Database: database, Now: now})
	if err != nil || retainedAfterClose.Windows == nil || retainedAfterClose.Windows.AllTime.Observed.Events != baselineEvents || retainedAfterClose.Windows.AllTime.Observed.Tokens.Output == nil || *retainedAfterClose.Windows.AllTime.Observed.Tokens.Output != baselineOutput {
		t.Fatalf("cancellation changed the retained public generation: snapshot=%+v err=%v", retainedAfterClose, err)
	}

	// Reopen with the same tiny batch and hourly cadence to prove that the same
	// persisted job advances after restart. Stop immediately at its first committed
	// resumed step; do not use the interruption budget for final convergence.
	resumed := make(chan replacementResumeBoundary, 1)
	releaseResumed := make(chan struct{})
	var releaseResumeOnce sync.Once
	releaseResume := func() { releaseResumeOnce.Do(func() { close(releaseResumed) }) }
	var resumeOnce sync.Once
	options.OnTrace = nil
	options.OnProgress = func(state bridge.UpdateState) {
		if state.BytesCommitted <= interrupted.BytesCommitted {
			return
		}
		job, active, _, persisted, readErr := readCommittedReplacement(database)
		if readErr != nil || !active || !sameReplacementIdentity(jobAtBoundary, job) || !replacementPositionAdvanced(jobAtBoundary, job) || persisted.BytesCommitted != state.BytesCommitted {
			return
		}
		resumeOnce.Do(func() {
			resumed <- replacementResumeBoundary{state: state, job: job}
			<-releaseResumed
		})
	}
	resumeCtx, cancelResume := context.WithCancel(context.Background())
	var resumedService *Service
	t.Cleanup(func() {
		cancelResume()
		releaseResume()
		if resumedService != nil {
			_ = resumedService.Close()
		}
	})
	resumedService = Start(resumeCtx, roots, options)
	var resumedAt replacementResumeBoundary
	select {
	case resumedAt = <-resumed:
	case <-time.After(90 * time.Second):
		cancelResume()
		releaseResume()
		_ = resumedService.Close()
		t.Fatal("reopened Start did not advance the persisted replacement job")
	}
	if !sameReplacementIdentity(jobAtBoundary, resumedAt.job) || !replacementPositionAdvanced(jobAtBoundary, resumedAt.job) || resumedAt.state.BytesCommitted <= interrupted.BytesCommitted {
		cancelResume()
		releaseResume()
		_ = resumedService.Close()
		t.Fatalf("reopen did not advance the same job with additional committed bytes: before=%+v after=%+v state=%+v", jobAtBoundary, resumedAt.job, resumedAt.state)
	}
	cancelResume()
	releaseResume()
	if err := resumedService.Close(); err != nil {
		t.Fatal(err)
	}
	jobAfterResume, activeAfterResume, publicationAfterResume, persistedAfterResume, err := readCommittedReplacement(database)
	if err != nil || !activeAfterResume || publicationAfterResume != 1 || !sameReplacementPosition(resumedAt.job, jobAfterResume) || persistedAfterResume.BytesCommitted != resumedAt.state.BytesCommitted || persistedAfterResume.Complete {
		t.Fatalf("closing after the first resumed commit did not preserve the exact unfinished job: before=%+v after=%+v active=%t publication=%d state=%+v err=%v", resumedAt.job, jobAfterResume, activeAfterResume, publicationAfterResume, persistedAfterResume, err)
	}

	// Final convergence uses production Advance defaults (zero options normalize to
	// 10,000 lines / 8 MiB) and the normal 30-second service cadence. No per-batch
	// SQLite observer runs on this production-budget pass.
	finalOptions := options
	finalOptions.Batch = bridge.AdvanceOptions{}
	finalOptions.Interval = 30 * time.Second
	finalOptions.OnProgress = nil
	finalOptions.OnTrace = nil
	finalCtx, cancelFinal := context.WithCancel(context.Background())
	var finalService *Service
	t.Cleanup(func() {
		cancelFinal()
		if finalService != nil {
			_ = finalService.Close()
		}
	})
	finalStarted := time.Now()
	finalService = Start(finalCtx, roots, finalOptions)
	service = finalService
	// The wait is a ceiling, not a speed requirement: it returns as soon as the report is ready. Under the race
	// detector on a machine at load 70-90 the replay took 4-5 minutes, so 180 seconds failed for load alone.
	final := awaitWithin(t, service, 7*time.Minute, func(s Snapshot) bool {
		return s.Status == "ready" || s.Status == "failed" || s.Status == "unavailable"
	})
	t.Logf("normal-budget final publication completed after %s (batch defaults, interval=%s)", time.Since(finalStarted), finalOptions.Interval)
	if final.Status != "ready" {
		cancelFinal()
		_ = service.Close()
		t.Fatalf("restarted production Start failed to publish completed report: status=%s diagnostics=%v", final.Status, final.Diagnostics)
	}
	finalEvents := baselineEvents - 64 + 96 + 1 + 1
	finalInput := finalEvents * 2
	finalOutput := baselineOutput - 64*2 + 96*7 + 9 + 11
	assertReplayTotals(t, final, finalEvents, finalInput, finalOutput)
	finalState := cacheState(t, database)
	if !finalState.Complete || finalState.BytesCommitted <= interrupted.BytesCommitted {
		cancelFinal()
		_ = service.Close()
		t.Fatalf("restart did not advance committed accounting beyond interrupted progress: interrupted=%+v final=%+v", interrupted, finalState)
	}
	if count, err := directoryCount(database); err != nil || count < int64(unrelatedDirs) {
		cancelFinal()
		_ = service.Close()
		t.Fatalf("unrelated persisted directory cache entries missing: count=%d want-at-least=%d err=%v", count, unrelatedDirs, err)
	}
	for _, path := range []string{targetPath, healthyPath, newHistoryPath, legacyPath, genericV1Path, genericV2Path} {
		cursor, size := sourceCursor(t, database, path)
		if cursor != size || size != fileSize(t, path) {
			cancelFinal()
			_ = service.Close()
			t.Fatalf("completed source has incomplete persisted byte cursor: source=%s cursor=%d size=%d", filepath.Base(path), cursor, size)
		}
		if path == targetPath && (cursor <= targetCursorBefore || size <= targetSizeBefore) {
			cancelFinal()
			_ = service.Close()
			t.Fatalf("replacement did not advance source cursor/extent: before=%d/%d after=%d/%d", targetCursorBefore, targetSizeBefore, cursor, size)
		}
		if path == healthyPath && (cursor <= healthyCursorBefore || size <= healthySizeBefore) {
			cancelFinal()
			_ = service.Close()
			t.Fatalf("healthy append did not advance source cursor/extent: before=%d/%d after=%d/%d", healthyCursorBefore, healthySizeBefore, cursor, size)
		}
	}
	finalEvidence := retainedEvidenceByID(t, database, root, targetPath)
	assertEvidencePreserved(t, baselineEvidence, finalEvidence)
	finalJob, finalJobActive, _, _, err := readCommittedReplacement(database)
	if err != nil || finalJobActive {
		cancelFinal()
		_ = service.Close()
		t.Fatalf("replacement job remains active after ready publication: job=%+v active=%t err=%v", finalJob, finalJobActive, err)
	}
	if err := service.Close(); err != nil {
		t.Fatal(err)
	}
	cancelFinal()
	assertSourceTreeUnchanged(t, root, intentionalSourceTree)

	// An incomplete discovery snapshot must preserve old totals but expose the
	// report as stale/partial, even when the retained SQL generation is complete.
	unlockPartial, err := config.Lock(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	partialStarted := make(chan struct{})
	partialRelease := make(chan struct{})
	partialInventory := collector.DiscoverySnapshot{Version: 1, Roots: roots, Complete: false}
	partialOptions := options
	partialOptions.Inventory = func() collector.DiscoverySnapshot { return partialInventory.Clone() }
	partialOptions.OnTrace = func(event bridge.TraceEvent) {
		if event.Event == "writer-lock.started" {
			close(partialStarted)
			<-partialRelease
		}
	}
	partialCtx, cancelPartial := context.WithCancel(context.Background())
	partialService := Start(partialCtx, roots, partialOptions)
	select {
	case <-partialStarted:
	case <-time.After(10 * time.Second):
		cancelPartial()
		unlockPartial()
		close(partialRelease)
		_ = partialService.Close()
		t.Fatal("partial production Start did not reach its writer boundary")
	}
	partial := snapshotJSONForTest(t, partialService)
	if partial.Status == "ready" || partial.Cache == nil || partial.Cache.Complete || !partial.Cache.Stale || partial.Windows == nil || !partial.Windows.AllTime.Pricing.Partial || partial.Windows.AllTime.Observed.Events != finalEvents {
		cancelPartial()
		unlockPartial()
		close(partialRelease)
		_ = partialService.Close()
		t.Fatalf("incomplete discovery misrepresented the retained report: %+v", partial)
	}
	cancelPartial()
	unlockPartial()
	close(partialRelease)
	_ = partialService.Close()
}

func genericizeMetadata(wire []byte) ([]byte, error) {
	var out strings.Builder
	for _, line := range strings.Split(strings.TrimSpace(string(wire)), "\n") {
		var row map[string]any
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			return nil, err
		}
		row["producer"] = "claude-code"
		encoded, err := json.Marshal(row)
		if err != nil {
			return nil, err
		}
		out.Write(encoded)
		out.WriteByte('\n')
	}
	return []byte(out.String()), nil
}

func writeOneRow(path string, row map[string]any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	data, err := json.Marshal(row)
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0600)
}

func assertReplayTotals(t *testing.T, got Snapshot, events, input, output int64) {
	t.Helper()
	if got.Windows == nil || got.Windows.AllTime.Observed.Events != events {
		t.Fatalf("real report event total mismatch: got=%+v want events=%d", got.Windows, events)
	}
	observed := got.Windows.AllTime.Observed.Tokens
	for _, check := range []struct {
		name string
		got  *int64
		want int64
	}{{"input", observed.Input, input}, {"output", observed.Output, output}, {"cache-read", observed.CacheRead, 0}, {"cache-write", observed.CacheWrite, 0}} {
		if check.got == nil || *check.got != check.want {
			t.Fatalf("real report %s total mismatch: got=%v want=%d", check.name, check.got, check.want)
		}
	}
	if got.Windows.AllTime.IndependentEvidence.Operations != 18 || got.Windows.AllTime.IndependentEvidence.SummaryRecords != 10 || got.Windows.AllTime.IndependentEvidence.DiagnosticRecords != 6 {
		t.Fatalf("generic-v2 emitted evidence was not retained by report query: %+v", got.Windows.AllTime.IndependentEvidence)
	}
}

type replacementBoundarySource struct {
	Path   string
	Agent  string
	Cursor int64
	Meta   struct {
		Dev, Inode, Size int64
	}
}

type replacementBoundaryJob struct {
	Source, Old   replacementBoundarySource
	Metadata      bool
	ReconcileOnly bool
	Phase         string
	CursorPath    string
	CursorRequest string
	CursorOffset  int64
	Cleanup       int
	Suspended     bool
	Rebasing      bool
}

type replacementResumeBoundary struct {
	state bridge.UpdateState
	job   replacementBoundaryJob
}

func readCommittedReplacement(database string) (replacementBoundaryJob, bool, int, bridge.UpdateState, error) {
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(database)+"?mode=ro")
	if err != nil {
		return replacementBoundaryJob{}, false, 0, bridge.UpdateState{}, err
	}
	defer db.Close()
	if err = db.Ping(); err != nil {
		return replacementBoundaryJob{}, false, 0, bridge.UpdateState{}, err
	}
	var publication int
	if err = db.QueryRow("SELECT active FROM replacement_publication WHERE id=1").Scan(&publication); err != nil {
		return replacementBoundaryJob{}, false, 0, bridge.UpdateState{}, err
	}
	var stateRaw string
	if err = db.QueryRow("SELECT value FROM settings WHERE key='update_state'").Scan(&stateRaw); err != nil {
		return replacementBoundaryJob{}, false, publication, bridge.UpdateState{}, err
	}
	var state bridge.UpdateState
	if err = json.Unmarshal([]byte(stateRaw), &state); err != nil {
		return replacementBoundaryJob{}, false, publication, bridge.UpdateState{}, err
	}
	var jobRaw string
	err = db.QueryRow("SELECT state FROM replacement_job WHERE id=1").Scan(&jobRaw)
	if err == sql.ErrNoRows {
		return replacementBoundaryJob{}, false, publication, state, nil
	}
	if err != nil {
		return replacementBoundaryJob{}, false, publication, state, err
	}
	var job replacementBoundaryJob
	if err = json.Unmarshal([]byte(jobRaw), &job); err != nil {
		return replacementBoundaryJob{}, false, publication, state, err
	}
	return job, true, publication, state, nil
}

func sameReplacementIdentity(a, b replacementBoundaryJob) bool {
	return a.Source.Path == b.Source.Path && a.Source.Agent == b.Source.Agent && a.Source.Meta.Dev == b.Source.Meta.Dev && a.Source.Meta.Inode == b.Source.Meta.Inode && a.Old.Path == b.Old.Path && a.Old.Agent == b.Old.Agent && a.Old.Meta.Dev == b.Old.Meta.Dev && a.Old.Meta.Inode == b.Old.Meta.Inode && a.Metadata == b.Metadata
}

func sameReplacementPosition(a, b replacementBoundaryJob) bool {
	return sameReplacementIdentity(a, b) && a.Phase == b.Phase && a.Source.Cursor == b.Source.Cursor && a.CursorPath == b.CursorPath && a.CursorRequest == b.CursorRequest && a.CursorOffset == b.CursorOffset && a.Cleanup == b.Cleanup
}

func replacementPositionAdvanced(before, after replacementBoundaryJob) bool {
	return sameReplacementIdentity(before, after) && (before.Phase != after.Phase || before.Source.Cursor != after.Source.Cursor || before.CursorPath != after.CursorPath || before.CursorRequest != after.CursorRequest || before.CursorOffset != after.CursorOffset || before.Cleanup != after.Cleanup)
}

func retainedEvidenceByID(t *testing.T, database, workspace, excludedSource string) map[string]string {
	t.Helper()
	engine, err := bridge.OpenReadOnly(context.Background(), database)
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	retained := map[string]string{}
	err = engine.VisitUsage(context.Background(), bridge.UsageQuery{ScopeRestricted: true, WorkspaceRoots: []string{workspace}}, func(row bridge.UsageRow) error {
		if row.Event.SourcePath == excludedSource {
			return nil
		}
		encoded, err := json.Marshal(row)
		if err != nil {
			return err
		}
		key := fmt.Sprintf("%s:%s:%s:%d", row.EvidenceRole, row.Event.EventID, row.Event.SourcePath, row.Event.Offset)
		retained[key] = string(encoded)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return retained
}

func assertEvidencePreserved(t *testing.T, before, after map[string]string) {
	t.Helper()
	for id, evidence := range before {
		if got, ok := after[id]; !ok || got != evidence {
			t.Fatalf("retained selected/evidence row changed outside replaced target: id=%s present=%t", id, ok)
		}
	}
}

func cacheState(t *testing.T, database string) bridge.UpdateState {
	t.Helper()
	engine, err := bridge.OpenReadOnly(context.Background(), database)
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	state, err := engine.CacheState(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func sourceCursor(t *testing.T, database, path string) (int64, int64) {
	t.Helper()
	db := readOnlyDatabase(t, database)
	defer db.Close()
	var raw string
	if err := db.QueryRow("SELECT state FROM sources WHERE path=?", path).Scan(&raw); err == nil {
		var source struct {
			Cursor int64
			Meta   struct {
				Size int64
			}
		}
		if err := json.Unmarshal([]byte(raw), &source); err != nil {
			t.Fatal(err)
		}
		return source.Cursor, source.Meta.Size
	}
	if err := db.QueryRow("SELECT state FROM claude_metadata_sources WHERE path=?", path).Scan(&raw); err != nil {
		t.Fatalf("source absent from committed accounting: %s: %v", filepath.Base(path), err)
	}
	var source struct {
		Cursor int64
		Meta   struct {
			Size int64
		}
	}
	if err := json.Unmarshal([]byte(raw), &source); err != nil {
		t.Fatal(err)
	}
	return source.Cursor, source.Meta.Size
}

func readOnlyDatabase(t *testing.T, database string) *sql.DB {
	t.Helper()
	uri := "file:" + filepath.ToSlash(database) + "?mode=ro"
	db, err := sql.Open("sqlite", uri)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Ping(); err != nil {
		db.Close()
		t.Fatal(err)
	}
	return db
}

func directoryCount(database string) (int64, error) {
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(database)+"?mode=ro")
	if err != nil {
		return 0, err
	}
	defer db.Close()
	var count int64
	err = db.QueryRow("SELECT count(*) FROM directories").Scan(&count)
	return count, err
}

func fileSize(t *testing.T, path string) int64 {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Size()
}

func assertSourceTreeUnchanged(t *testing.T, root string, before map[string][32]byte) {
	t.Helper()
	seen := make(map[string]bool)
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || !entry.Type().IsRegular() {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if before[path] != sha256.Sum256(data) {
			return fmt.Errorf("source fixture changed during read-only accounting: %s", filepath.Base(path))
		}
		seen[path] = true
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(seen) != len(before) {
		t.Fatalf("source file inventory changed during read-only accounting: before=%d after=%d", len(before), len(seen))
	}
}

func sourceTreeSnapshot(t *testing.T, root string) map[string][32]byte {
	t.Helper()
	out, err := captureSourceTree(root)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func captureSourceTree(root string) (map[string][32]byte, error) {
	out := make(map[string][32]byte)
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || !entry.Type().IsRegular() {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		out[path] = sha256.Sum256(data)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
