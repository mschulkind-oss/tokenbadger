package spend

import "testing"

// A read-only open waits for a writer the same thirty seconds the writing engine does. Without the wait a reader
// that arrives while another connection is recovering the write-ahead log fails at once with "database is locked".
func TestReadOnlyOpenWaitsForWriters(t *testing.T) {
	e, _, _, db := testEngine(t, 1)
	_ = e
	ro, err := OpenReadOnly(testContext, db)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	var ms int
	if err := ro.db.QueryRowContext(testContext, "PRAGMA busy_timeout").Scan(&ms); err != nil {
		t.Fatal(err)
	}
	if ms != 30000 {
		t.Fatalf("read-only busy timeout is %d ms, want 30000", ms)
	}
}
