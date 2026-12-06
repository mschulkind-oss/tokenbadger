package collect

import (
	"context"
	"testing"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger"
)

// A pass that is interrupted the moment it reaches repricing still reprices one batch, so a catalog change is
// applied even while new work arrives without a pause. Checking the interrupt first let steady activity starve
// repricing: every pass ended before its first batch.
func TestInterruptedPassStillRepricesOneBatch(t *testing.T) {
	s := newFakeStore()
	s.reprice = 3 * ledger.RepriceBatch
	c := New(opts(s, nil))
	always := func() bool { return true }
	for pass := 1; pass <= 3; pass++ {
		if err := c.pass(context.Background(), func(context.Context) error { return nil }, always); err != nil {
			t.Fatal(err)
		}
		s.mu.Lock()
		got := s.reprices
		s.mu.Unlock()
		if got != pass {
			t.Fatalf("after %d interrupted passes %d batches were repriced, want %d", pass, got, pass)
		}
	}
}
