package spend

import (
	"path/filepath"
	"testing"
)

func TestReplacementEarlyMetadataRebasePreservesUnfrozenView(t *testing.T) {
	e, cfg, repo, db := testEngine(t, 1)
	p := filepath.Join(repo, ".yolo/home/claude/projects/.cloud-usage/claude-v2/a.jsonl")
	writeRows(t, p, focusedV2(t, 1), focusedV2(t, 2))
	focusedFinish(t, e, cfg, AdvanceOptions{})
	ro, err := OpenReadOnly(testContext, db)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	writeRows(t, p, focusedV2(t, 10), focusedV2(t, 11), focusedV2(t, 12))
	opts := AdvanceOptions{MaxLines: 1, MaxBytes: 20000}
	for i := 0; i < 100; i++ {
		if _, err = e.Advance(testContext, cfg, opts); err != nil {
			t.Fatal(err)
		}
		j, active, err := loadReplacement(testContext, e.db)
		if err != nil {
			t.Fatal(err)
		}
		if active && j.Phase == "parse" && j.Source.Cursor > 0 {
			break
		}
		if i == 99 {
			t.Fatal("no partial parsing phase")
		}
	}
	// Change already consumed bytes, not just the suffix checkpoint.
	writeRows(t, p, focusedV2(t, 20), focusedV2(t, 21), focusedV2(t, 22), focusedV2(t, 23))
	for i := 0; i < 1000; i++ {
		s, err := e.Advance(testContext, cfg, opts)
		if err != nil {
			t.Fatal(err)
		}
		_, active, err := loadReplacement(testContext, e.db)
		if err != nil {
			t.Fatal(err)
		}
		n := focusedCount(t, ro, UsageQuery{}, "independent-operation")
		if active && n != 2 {
			t.Fatalf("rebase lost original independent view: %d", n)
		}
		if s.Complete {
			if n != 4 {
				t.Fatal("incorrect final metadata publication", n)
			}
			return
		}
	}
	t.Fatal("early rebase did not complete")
}
