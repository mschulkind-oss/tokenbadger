package ledger

import (
	"context"
	"testing"
)

// TestConnectionsKeepTempInMemory guards against sort and grouping scratch going to disk: with the
// default setting SQLite writes it to a file under /var/tmp on every such query.
func TestConnectionsKeepTempInMemory(t *testing.T) {
	dir := stateDir(t)
	s := openAt(t, dir, embedded(t))
	r, err := OpenReadOnly(context.Background(), dir, embedded(t))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	const memory = 2
	var got int
	if err := s.db.QueryRow(`PRAGMA temp_store`).Scan(&got); err != nil || got != memory {
		t.Errorf("writer temp_store = %d (%v), want %d", got, err, memory)
	}
	// Every pooled reader connection must carry the setting, not just the first.
	conns := make([]interface{ Close() error }, 0, 4)
	for i := 0; i < 4; i++ {
		c, err := r.db.Conn(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		conns = append(conns, c)
		if err := c.QueryRowContext(context.Background(), `PRAGMA temp_store`).Scan(&got); err != nil || got != memory {
			t.Errorf("reader connection %d temp_store = %d (%v), want %d", i, got, err, memory)
		}
	}
	for _, c := range conns {
		c.Close()
	}
}
