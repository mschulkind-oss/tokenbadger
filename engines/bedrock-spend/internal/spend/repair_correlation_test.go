package spend

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func emittedCollector(t *testing.T) map[string]any {
	t.Helper()
	data, err := os.ReadFile("testdata/cloud-v2-emitted.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	scanner.Buffer(make([]byte, 65536), 65536)
	for scanner.Scan() {
		r, err := parseRow(scanner.Bytes())
		if err != nil {
			t.Fatal(err)
		}
		if r["source"] == "collector.api_request" {
			return r
		}
	}
	t.Fatal("missing emitted collector")
	return nil
}
func TestRepairExactCorrelationAndCopiedObservations(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 1)
	transcript := testClaude("response-x", 1)
	transcript["sessionId"] = "s"
	transcript["requestId"] = "request-x"
	base := filepath.Join(repo, ".yolo/home/claude/projects")
	writeRows(t, filepath.Join(base, "session.jsonl"), transcript)
	observed := func(v string) map[string]any {
		return map[string]any{"state": "observed", "source": "collector.api_request.attributes", "value": v}
	}
	row := func(seq int, session string, provider bool) map[string]any {
		r := emittedCollector(t)
		writer := r["writer_id"].(string)
		r["sequence"] = seq
		r["observation_id"] = fmt.Sprintf("%s:%d", writer, seq)
		r["operation_id"] = fmt.Sprintf("local:%032x", seq)
		tel := object(r["telemetry"])
		tel["session"] = observed(session)
		tel["client_request"] = observed("request-x")
		if provider {
			tel["provider_request"] = observed("request-x")
		} else {
			tel["provider_request"] = map[string]any{"state": "unavailable", "reason": "not-reported"}
		}
		return r
	}
	first := row(100, "s", true)
	dir := filepath.Join(base, ".cloud-usage/claude-v2")
	writeRows(t, filepath.Join(dir, "a.jsonl"), first, row(101, "other-session", true), row(102, "s", false))
	writeRows(t, filepath.Join(dir, "b.jsonl"), first)
	var state UpdateState
	var err error
	for i := 0; i < 20; i++ {
		state, err = e.Advance(testContext, cfg, AdvanceOptions{MaxLines: 1})
		if err != nil {
			t.Fatal(err)
		}
		if state.Complete {
			break
		}
	}
	if !state.Complete {
		t.Fatal(state)
	}
	selected, summaries, matched := 0, 0, 0
	if err = e.VisitUsage(testContext, UsageQuery{}, func(r UsageRow) error {
		if r.EvidenceRole == "selected-response" {
			selected++
			if r.Event.Provider != nil || r.Event.Route != nil || r.Price.CostUSD != nil {
				t.Fatal("metadata intent became selected pricing", r)
			}
		}
		if r.EvidenceRole == "summary" {
			summaries++
			if strings.Contains(strings.Join(r.Event.Warnings, ","), "exact-provider-session-correlation") {
				matched++
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if selected != 1 || summaries != 3 || matched != 1 {
		t.Fatal("duplicated or namespace/time/intent correlation", selected, summaries, matched)
	}
}
