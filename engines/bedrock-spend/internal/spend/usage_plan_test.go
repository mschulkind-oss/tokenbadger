package spend

import (
	"context"
	"strings"
	"testing"
)

func TestUsageCorrelationDoesNotRescanSelectedHistoryPerObservation(t *testing.T) {
	for _, published := range []bool{true, false} {
		name := "current"
		if published {
			name = "published"
		}
		t.Run(name, func(t *testing.T) {
			e, _, _, _ := testEngine(t, 1)
			ctx := context.Background()
			if !published {
				if _, err := e.db.ExecContext(ctx, "DROP VIEW published_usage"); err != nil {
					t.Fatal(err)
				}
			}
			query, err := usageRowsQuery(ctx, e.db)
			if err != nil {
				t.Fatal(err)
			}
			rows, err := e.db.QueryContext(ctx, "EXPLAIN QUERY PLAN "+query)
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			type node struct {
				parent int
				detail string
			}
			nodes := map[int]node{}
			for rows.Next() {
				var id, parent, unused int
				var detail string
				if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
					t.Fatal(err)
				}
				nodes[id] = node{parent, detail}
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			for id, n := range nodes {
				if !strings.HasPrefix(n.detail, "SCAN s") && !strings.HasPrefix(n.detail, "SCAN r") && !strings.HasPrefix(n.detail, "SCAN k") {
					continue
				}
				for p := nodes[id].parent; p != 0; p = nodes[p].parent {
					ancestor, ok := nodes[p]
					if !ok {
						break
					}
					if strings.HasPrefix(ancestor.detail, "MATERIALIZE correlation_keys") {
						// SQLite can put a one-time materialization beneath the first
						// scalar lookup in its plan. Its input scan is not repeated.
						break
					}
					if strings.Contains(ancestor.detail, "CORRELATED SCALAR SUBQUERY") {
						t.Fatalf("per-observation correlation rescans selected history: %s below %s", n.detail, ancestor.detail)
					}
				}
			}
		})
	}
}
