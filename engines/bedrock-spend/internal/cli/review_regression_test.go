package cli

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mschulkind-oss/bedrock-spend/internal/spend"
)

func TestDateRangeEnvelopePreservesSchemaOneFields(t *testing.T) {
	_, repo, config := fixture(t)
	path := filepath.Join(repo, ".yolo/home/claude/projects/session.jsonl")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var row map[string]any
	if err = json.Unmarshal(data, &row); err != nil {
		t.Fatal(err)
	}
	delete(row, "timestamp")
	row["message"].(map[string]any)["id"] = "msg_undated"
	undated, _ := json.Marshal(row)
	if err = os.WriteFile(path, append(data, append(undated, '\n')...), 0600); err != nil {
		t.Fatal(err)
	}
	code, out, stderr := invoke(common(config, "--project", repo, "--agent", "claude", "--model", "claude-opus-5-5", "--from", "2026-10-08", "--to", "2026-10-08")...)
	if code != 0 {
		t.Fatal(stderr)
	}
	var result struct {
		DateRange map[string]any `json:"date_range"`
	}
	if err = json.Unmarshal([]byte(out), &result); err != nil {
		t.Fatal(err)
	}
	if result.DateRange["from_date"] != "2026-10-08" || result.DateRange["to_date"] != "2026-10-08" || result.DateRange["undated_events_outside_range"] != float64(1) {
		t.Fatalf("schema-1 range fields missing/wrong: %+v", result.DateRange)
	}
}

func TestPartialHumanGroupsRetainKnownCost(t *testing.T) {
	var out bytes.Buffer
	summary := spend.Summary{Events: 1, KnownCostUSD: "114.597505305", Partial: true}
	value := reportEnvelope{Report: spend.Report{Today: spend.Window{ByProject: map[string]spend.Summary{"dotfiles": summary}}}}
	if err := renderHuman(&out, value, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "USD unknown/partial (known 114.597505305)") {
		t.Fatalf("known partial subtotal hidden: %s", out.String())
	}
}

type failingWriter struct{ err error }

func (w failingWriter) Write([]byte) (int, error) { return 0, w.err }

func TestHumanWriteFailuresStopScanReportAndWatch(t *testing.T) {
	_, _, config := fixture(t)
	failure := errors.New("output sentinel failure")
	for _, command := range []string{"scan", "report", "watch"} {
		t.Run(command, func(t *testing.T) {
			args := []string{command, "--config", config, "--no-native", "--format", "human"}
			if command == "watch" {
				args = append(args, "--max-updates", "1")
			}
			var stderr bytes.Buffer
			if code := Run(context.Background(), args, failingWriter{failure}, &stderr); code == 0 || !strings.Contains(stderr.String(), failure.Error()) {
				t.Fatalf("lost output reported success: code=%d stderr=%q", code, stderr.String())
			}
		})
	}
	if err := renderHuman(failingWriter{failure}, scanEnvelope{}, false); !errors.Is(err, failure) {
		t.Fatalf("did not propagate writer error: %v", err)
	}
}

func TestDefaultCLIScanReportDoesNotRebuildPriceCache(t *testing.T) {
	base, _, config := fixture(t)
	if code, _, stderr := invoke("scan", "--config", config, "--no-native", "--format", "json"); code != 0 {
		t.Fatal(stderr)
	}
	db, err := sql.Open("sqlite", filepath.Join(base, "state", "usage-go.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec("CREATE TRIGGER reject_reprice BEFORE INSERT ON priced_requests BEGIN SELECT RAISE(ABORT,'unexpected default cache reprice'); END"); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := invoke(common(config, "--mode", "best_available")...); code != 0 {
		t.Fatal(stderr)
	}
}
