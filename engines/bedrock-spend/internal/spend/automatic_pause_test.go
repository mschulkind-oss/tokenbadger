package spend

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAutomaticMissingReplacementRetainsAndHealthyProgress(t *testing.T) {
	for _, phase := range []string{"parse", "publish"} {
		t.Run(phase, func(t *testing.T) { automaticMissingReplacement(t, phase) })
	}
}
func automaticMissingReplacement(t *testing.T, phase string) {
	e, cfg, repo, _ := testEngine(t, 1)
	p := filepath.Join(repo, ".yolo/home/pi/agent/sessions/a.jsonl")
	writeRows(t, p, testHeader("replace", repo, ""), testPi("old", 1))
	focusedFinish(t, e, cfg, AdvanceOptions{})
	writeRows(t, p, testHeader("replace", repo, ""), testPi("new", 2))
	opts := AdvanceOptions{MaxLines: 1, MaxBytes: 20000}
	for i := 0; i < 200; i++ {
		if _, err := e.Advance(testContext, cfg, opts); err != nil {
			t.Fatal(err)
		}
		j, exists, err := loadReplacement(testContext, e.db)
		if err != nil {
			t.Fatal(err)
		}
		if exists && j.Phase == phase {
			break
		}
		if i == 199 {
			t.Fatal("did not reach parse")
		}
	}
	if err := os.Rename(p, p+".offline"); err != nil {
		t.Fatal(err)
	}
	cfg.DiscoveryIncomplete = true
	healthy := filepath.Join(repo, ".yolo/home/pi/agent/sessions/z.jsonl")
	writeRows(t, healthy, testHeader("healthy", repo, ""), testPi("healthy", 3))
	for i := 0; i < 100; i++ {
		s, err := e.Advance(testContext, cfg, opts)
		if err != nil {
			t.Fatalf("partial refresh: %v", err)
		}
		if s.Complete {
			t.Fatal("missing replacement claimed complete")
		}
		if automaticCount(t, e, UsageQuery{}) == 2 {
			break
		}
		if i == 99 {
			t.Fatal("healthy source starved")
		}
	}
	if output := focusedOutput(t, e); output != 4 {
		t.Fatalf("paused published output=%d", output)
	}
	r := mustReport(t, e, ReportQuery{})
	if r.Today.Tokens["output"] != 4 {
		t.Fatalf("paused aggregate output=%d", r.Today.Tokens["output"])
	}
	writeRows(t, healthy, testHeader("healthy", repo, ""), testPi("healthy-rewrite", 7))
	for i := 0; i < 10; i++ {
		if _, err := e.Advance(testContext, cfg, opts); err != nil {
			t.Fatal(err)
		}
	}
	if output := focusedOutput(t, e); output != 4 {
		t.Fatalf("suspended healthy rewrite lost old publication=%d", output)
	}
	if err := os.Rename(p+".offline", p); err != nil {
		t.Fatal(err)
	}
	cfg.DiscoveryIncomplete = false
	focusedFinish(t, e, cfg, opts)
	if n := automaticCount(t, e, UsageQuery{}); n != 2 {
		t.Fatalf("resumed facts=%d", n)
	}
	if output := focusedOutput(t, e); output != 9 {
		t.Fatalf("replacement/healthy output=%d", output)
	}
}
