package cli

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mschulkind-oss/bedrock-spend/internal/spend"
	_ "modernc.org/sqlite"
)

const cliStamp = "2026-10-08T12:00:00Z"

func fixture(t *testing.T) (string, string, string) {
	t.Helper()
	base := t.TempDir()
	repo := filepath.Join(base, "repo")
	history := filepath.Join(repo, ".yolo", "home", "claude", "projects")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(history, 0700); err != nil {
		t.Fatal(err)
	}
	row := map[string]any{"type": "assistant", "timestamp": cliStamp, "cwd": repo, "sessionId": "cli-session", "route": "global",
		"message": map[string]any{"role": "assistant", "id": "msg_cli_test", "model": "claude-opus-5-5",
			"usage": map[string]any{"input_tokens": 2, "output_tokens": 10, "cache_read_input_tokens": 0, "cache_creation_input_tokens": 0, "service_tier": "standard"}}}
	data, err := json.Marshal(row)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(history, "session.jsonl"), append(data, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(base, "config.json")
	db := filepath.Join(base, "state", "usage-go.sqlite")
	payload, _ := json.Marshal(map[string]any{"workspace_roots": []string{repo}, "database": db, "timezone": "UTC", "mode": "as_of_current_rates"})
	if err = os.WriteFile(config, payload, 0600); err != nil {
		t.Fatal(err)
	}
	return base, repo, config
}

func invoke(args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), args, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}
func common(config string, args ...string) []string {
	return append([]string{"report", "--config", config, "--no-native", "--format", "json", "--now", "2026-10-08T13:00:00Z"}, args...)
}

func TestRunJSONFiltersAndMetadataNoOp(t *testing.T) {
	base, repo, config := fixture(t)
	code, out, errText := invoke(common(config, "--root", repo, "--project", repo, "--agent", "claude", "--model", "claude-opus-5-5", "--from", "2026-10-08", "--to", "2026-10-08")...)
	if code != 0 {
		t.Fatalf("Run failed: %s", errText)
	}
	var report map[string]any
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatal(err)
	}
	if report["cli_schema_version"] != float64(1) || report["pricing_mode"] != "as_of_current_rates" {
		t.Fatalf("wrong report envelope: %s", out)
	}
	if got := report["today"].(map[string]any)["events"]; got != float64(1) {
		t.Fatalf("expected one filtered event, got %v", got)
	}
	if got := report["date_range"].(map[string]any)["events"]; got != float64(1) {
		t.Fatalf("inclusive Go CLI date range omitted event: %v", got)
	}

	scanArgs := []string{"scan", "--config", config, "--database", filepath.Join(base, "scan-state", "usage-go.sqlite"), "--root", repo, "--workers", "1", "--no-native", "--format", "json"}
	code, out, errText = invoke(scanArgs...)
	if code != 0 {
		t.Fatalf("first scan failed: %s", errText)
	}
	var first scanEnvelope
	if err := json.Unmarshal([]byte(out), &first); err != nil {
		t.Fatal(err)
	}
	if first.LinesRead != 1 || first.FilesOpened != 1 {
		t.Fatalf("first scan did not import fixture: %+v", first.ScanStats)
	}
	code, out, errText = invoke(scanArgs...)
	if code != 0 {
		t.Fatalf("second scan failed: %s", errText)
	}
	var second scanEnvelope
	if err := json.Unmarshal([]byte(out), &second); err != nil {
		t.Fatal(err)
	}
	if second.LinesRead != 0 || second.FilesOpened != 0 || second.FilesHashed != 0 {
		t.Fatalf("metadata no-op opened or reimported unchanged history: %+v", second.ScanStats)
	}
}

func TestInvalidConfigAndArguments(t *testing.T) {
	base, _, config := fixture(t)
	bad := filepath.Join(base, "bad.json")
	for _, payload := range []string{`{"workspace_roots":"not-a-list"}`, `{"assumptions":[{"unexpected":true}]}`} {
		if err := os.WriteFile(bad, []byte(payload), 0600); err != nil {
			t.Fatal(err)
		}
		if code, _, stderr := invoke("scan", "--config", bad, "--no-native"); code != 2 || !strings.Contains(stderr, "config") {
			t.Fatalf("invalid config was not rejected: %d %s", code, stderr)
		}
	}
	for _, tc := range [][]string{
		{"scan", "--config", config, "--workers", "0"},
		{"report", "--config", config, "--from", "2026-10-08"},
		{"watch", "--config", config, "--poll-seconds", "0"},
		{"watch", "--config", config, "--poll-seconds", "NaN"},
		{"watch", "--config", config, "--max-updates", "0"},
		{"report", "--config", config, "--agent", "other"},
		{"report", "--config", config, "--surprise"},
		{"scan", "--config", config, "--mode", "bogus"},
		{"scan", "--config", config, "--from", "2026-10-08"},
		{"scan", "--config", config, "--poll-seconds", "-5"},
		{"scan", "--config", config, "--max-updates", "1"},
		{"scan", "--config", config, "--catalog", "c.json"},
		{"scan", "--config", config, "--assumptions-file", "a.json"},
		{"scan", "--config", config, "--project", "/tmp"},
		{"scan", "--config", config, "--agent", "claude"},
		{"scan", "--config", config, "--model", "claude-opus-5-5"},
		{"scan", "--config", config, "--now", "2026-10-08T00:00:00Z"},
		{"report", "--config", config, "--poll-seconds", "5"},
		{"report", "--config", config, "--max-updates", "1"},
	} {
		if code, _, stderr := invoke(tc...); code != 2 || !strings.Contains(stderr, "bedrock-spend:") {
			t.Errorf("invalid args accepted or lacked useful diagnostic: %#v => %d %q", tc, code, stderr)
		}
	}
}

func TestNativeStateUsesSeparateDefaultAndRefusesPythonSchemaUntouched(t *testing.T) {
	base, repo, config := fixture(t)
	state := filepath.Join(base, "xdg")
	t.Setenv("XDG_STATE_HOME", state)
	// The configured Python-style name remains foreign and untouched.
	pythonDB := filepath.Join(base, "usage.sqlite")
	foreign, err := sql.Open("sqlite", pythonDB)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = foreign.Exec("PRAGMA user_version=1; CREATE TABLE python_usage(value TEXT); INSERT INTO python_usage VALUES('sentinel')"); err != nil {
		t.Fatal(err)
	}
	foreign.Close()
	before, err := os.ReadFile(pythonDB)
	if err != nil {
		t.Fatal(err)
	}
	code, _, stderr := invoke("scan", "--config", config, "--no-native", "--root", repo, "--database", pythonDB)
	if code == 0 || !strings.Contains(stderr, "separate usage-go.sqlite") {
		t.Fatalf("foreign Python schema not refused: %d %s", code, stderr)
	}
	after, err := os.ReadFile(pythonDB)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("refusal modified Python database")
	}

	// No explicit database/config path uses XDG config and native state defaults.
	configData, _ := os.ReadFile(config)
	var cfg map[string]any
	_ = json.Unmarshal(configData, &cfg)
	delete(cfg, "database")
	configHome := filepath.Join(base, "xdg-config")
	if err := os.MkdirAll(filepath.Join(configHome, "bedrock-spend"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CONFIG_HOME", configHome)
	data, _ := json.Marshal(cfg)
	if err := os.WriteFile(filepath.Join(configHome, "bedrock-spend", "config.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	code, out, stderr := invoke("scan", "--no-native", "--format", "json")
	if code != 0 {
		t.Fatalf("default DB scan failed: %s", stderr)
	}
	var result map[string]any
	_ = json.Unmarshal([]byte(out), &result)
	got := result["database"].(string)
	want := filepath.Join(state, "bedrock-spend", "usage-go.sqlite")
	if got != want {
		t.Fatalf("native default DB %q, want %q", got, want)
	}
	if _, err := os.Stat(filepath.Join(state, "bedrock-spend", "usage.sqlite")); !os.IsNotExist(err) {
		t.Fatalf("Python usage.sqlite unexpectedly created or inspected: %v", err)
	}
}

type cancelAfterReports struct {
	buffer  bytes.Buffer
	cancel  context.CancelFunc
	reports int
}

func (w *cancelAfterReports) Write(data []byte) (int, error) {
	n, err := w.buffer.Write(data)
	w.reports += bytes.Count(data, []byte("\n"))
	if w.reports >= 2 {
		w.cancel()
	}
	return n, err
}

func TestWatchIntervalsFlushingAndCancellation(t *testing.T) {
	_, _, config := fixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stdout := &cancelAfterReports{cancel: cancel}
	var stderr bytes.Buffer
	started := time.Now()
	code := Run(ctx, []string{"watch", "--config", config, "--no-native", "--format", "json", "--poll-seconds", "0.04", "--now", "2026-10-08T13:00:00Z"}, stdout, &stderr)
	if code != 0 {
		t.Fatalf("watch returned %d: %s", code, stderr.String())
	}
	if time.Since(started) > time.Second {
		t.Fatal("watch failed to honor its poll/cancellation schedule")
	}
	lines := strings.Split(strings.TrimSpace(stdout.buffer.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected two immediate newline-delimited reports, got %q", stdout.buffer.String())
	}
	for _, line := range lines {
		var value map[string]any
		if err := json.Unmarshal([]byte(line), &value); err != nil {
			t.Fatalf("invalid watch NDJSON: %v", err)
		}
	}
	for _, interval := range []string{"5", "30"} {
		parsed, err := parseArgs([]string{"watch", "--poll-seconds", interval})
		if err != nil || parsed.pollSeconds != map[string]float64{"5": 5, "30": 30}[interval] {
			t.Fatalf("supported %ss interval rejected: %+v %v", interval, parsed, err)
		}
	}
}

func TestHumanCoverageWarningsAreSummarizedWithOptionalDetails(t *testing.T) {
	warnings := []spend.Diagnostic{{Code: "missing-root", Path: "/one"}, {Code: "missing-root", Path: "/two"}, {Code: "symlink-outside-root", Path: "/three"}, {Code: "missing-root", Path: "/four"}}
	var summary, detail bytes.Buffer
	renderWarnings(&summary, warnings, false)
	renderWarnings(&detail, warnings, true)
	if !strings.Contains(summary.String(), "missing-root: 3") || strings.Count(summary.String(), `"code":"`) != 3 {
		t.Fatalf("warnings not summarized with three examples: %s", summary.String())
	}
	if strings.Count(detail.String(), `"code":"`) != len(warnings) {
		t.Fatalf("details omitted warning evidence: %s", detail.String())
	}
}

func TestHelpOutputAndCheckoutEntryExplainsMissingBuild(t *testing.T) {
	_, out, errText := invoke("watch", "--help")
	if errText != "" || !strings.Contains(out, "--poll-seconds") || !strings.Contains(out, "explicit native build") {
		t.Fatalf("help output incomplete: stdout=%q stderr=%q", out, errText)
	}
	root := filepath.Clean(filepath.Join("..", ".."))
	entry := filepath.Join(root, "bedrock-spend")
	binary := filepath.Join(root, "bedrock-spend-go")
	if _, err := os.Stat(binary); err == nil {
		t.Skip("native binary already present")
	}
	cmd := exec.Command(entry, "scan")
	commandOutput, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(commandOutput), "go build -o ./bedrock-spend-go ./cmd/bedrock-spend") {
		t.Fatalf("missing build guidance: %v %s", err, commandOutput)
	}
}

func TestNativeBinaryStopsOnSIGINTAndSIGTERM(t *testing.T) {
	_, _, config := fixture(t)
	working, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	moduleRoot := filepath.Clean(filepath.Join(working, "..", ".."))
	binary := filepath.Join(t.TempDir(), "bedrock-spend")
	build := exec.Command("go", "build", "-o", binary, "./cmd/bedrock-spend")
	build.Dir = moduleRoot
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build native CLI for signal test: %v\n%s", err, output)
	}
	for _, sig := range []os.Signal{os.Interrupt, syscall.SIGTERM} {
		cmd := exec.Command(binary, "watch", "--config", config, "--no-native", "--format", "json", "--poll-seconds", "60", "--now", "2026-10-08T13:00:00Z")
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		stderr, err := cmd.StderrPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err = cmd.Start(); err != nil {
			t.Fatal(err)
		}
		line := make(chan error, 1)
		go func() {
			_, readErr := bufio.NewReader(stdout).ReadString('\n')
			line <- readErr
		}()
		select {
		case err = <-line:
			if err != nil {
				cmd.Process.Kill()
				cmd.Wait()
				errorText, _ := io.ReadAll(stderr)
				t.Fatalf("watch failed before first report: %v %s", err, errorText)
			}
		case <-time.After(5 * time.Second):
			cmd.Process.Kill()
			cmd.Wait()
			t.Fatal("watch did not immediately emit its first report")
		}
		if err = cmd.Process.Signal(sig); err != nil {
			cmd.Process.Kill()
			cmd.Wait()
			t.Fatalf("send %v: %v", sig, err)
		}
		waited := make(chan error, 1)
		go func() { waited <- cmd.Wait() }()
		select {
		case err = <-waited:
			if err != nil {
				errorText, _ := io.ReadAll(stderr)
				t.Fatalf("watch did not exit cleanly on %v: %v %s", sig, err, errorText)
			}
		case <-time.After(3 * time.Second):
			cmd.Process.Kill()
			<-waited
			t.Fatalf("watch did not stop promptly on %v", sig)
		}
	}
}
