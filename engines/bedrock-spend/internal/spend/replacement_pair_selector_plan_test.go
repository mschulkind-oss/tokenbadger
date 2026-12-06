package spend

import (
	"fmt"
	"strings"
	"testing"
)

func TestScannedEmptyPairSelectorUsesCompositePrimaryKeyRange(t *testing.T) {
	e, _, _, _ := testEngine(t, 1)
	defer e.Close()
	for i := 0; i < 437; i++ {
		if _, err := e.db.ExecContext(testContext, "INSERT INTO replacement_pairs(session,request,state,done) VALUES(?,?,?,0)", "orphan-session", fmt.Sprintf("orphan-request-%03d", i), encode(pairReduction{CursorOffset: -1, Scanned: true})); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.db.ExecContext(testContext, "INSERT INTO replacement_pairs(session,request,state,done) VALUES(?,?,?,0)", "other-session", "orphan-request-000", encode(pairReduction{CursorOffset: -1, Scanned: true})); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.ExecContext(testContext, "UPDATE replacement_pairs SET done=1 WHERE session=? AND request=?", "orphan-session", "orphan-request-000"); err != nil {
		t.Fatal(err)
	}
	selector := replacementPairFinalizeCandidateSQL
	for _, cursor := range []struct {
		name, session, request, wantSession, want string
		wantDone                                  int
	}{
		{"first", "", "", "orphan-session", "orphan-request-000", 1},
		{"later-same-session", "orphan-session", "orphan-request-219", "orphan-session", "orphan-request-220", 0},
		{"next-session", "orphan-session", "orphan-request-999", "other-session", "orphan-request-000", 0},
	} {
		args := []any{cursor.session, cursor.request, replacementPairFinalizeReserveBytes / 8}
		rows, err := e.db.QueryContext(testContext, "EXPLAIN QUERY PLAN "+selector, args...)
		if err != nil {
			t.Fatal(err)
		}
		var details []string
		for rows.Next() {
			var id, parent, aux int
			var detail string
			if err := rows.Scan(&id, &parent, &aux, &detail); err != nil {
				rows.Close()
				t.Fatal(err)
			}
			details = append(details, detail)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			t.Fatal(err)
		}
		rows.Close()
		plan := strings.Join(details, " | ")
		t.Logf("sqlite plan rows=%d cursor=%s detail=%s", 438, cursor.name, plan)
		if strings.Contains(plan, "MULTI-INDEX OR") || strings.Contains(plan, "TEMP B-TREE FOR ORDER BY") || !strings.Contains(plan, "SEARCH p USING INDEX sqlite_autoindex_replacement_pairs_1 ((session,request)>(?,?))") {
			t.Fatalf("%s cursor lacks bounded composite-key range plan: %s", cursor.name, plan)
		}
		var session, request, state string
		var done, eligible int
		if err = e.db.QueryRowContext(testContext, selector, args...).Scan(&session, &request, &state, &done, &eligible); err != nil {
			t.Fatal(err)
		}
		if session != cursor.wantSession || request != cursor.want || done != cursor.wantDone || eligible != 1 {
			t.Fatalf("%s cursor selected (%q,%q), done=%d eligible=%d; want (%q,%q), done=%d eligible=1", cursor.name, session, request, done, eligible, cursor.wantSession, cursor.want, cursor.wantDone)
		}
		t.Logf("cursor=%s selected=(%q,%q)", cursor.name, session, request)
	}
	var version string
	var count int
	if err := e.db.QueryRowContext(testContext, "SELECT sqlite_version()").Scan(&version); err != nil {
		t.Fatal(err)
	}
	if err := e.db.QueryRowContext(testContext, "SELECT count(*) FROM replacement_pairs").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 438 {
		t.Fatalf("plan fixture has %d rows, want representative retained count 438", count)
	}
	t.Logf("backend=modernc.org/sqlite sqlite_version=%s rows=%d", version, count)
}
