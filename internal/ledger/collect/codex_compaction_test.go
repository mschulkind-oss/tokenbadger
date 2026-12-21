package collect

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger"
)

func codexSessionFile(t *testing.T, w, session string, rows ...string) string {
	t.Helper()
	dir := filepath.Join(piRoot(w), "--placeholder-project--")
	p := filepath.Join(dir, t0.Format("2006-01-02T15-04-05.000Z")+"_"+session+".jsonl")
	var lines [][]byte
	for _, r := range rows {
		lines = append(lines, []byte(r))
	}
	appendFile(t, p, lines...)
	return p
}

// Current Codex compaction rows are counted once, keep the assistant reply's carried model and
// provider, stay distinct from the reply and from each other, and ignore a duplicated artifact copy.
func TestPiCodexCompactionSuccessAndFailedRows(t *testing.T) {
	w := tempDir(t)
	const sess = "66666666-6666-4666-8666-666666666666"
	rows := []string{
		`{"type":"session","id":"` + sess + `","version":3,"cwd":"/w"}`,
		`{"type":"message","id":"m1","timestamp":"` + t0.Format(time.RFC3339) + `","message":{"role":"assistant","model":"gpt-6.3-astra","provider":"openai-codex","responseId":"resp-m1","stopReason":"stop","timestamp":` + itoa(t0.UnixMilli()) + `,"usage":{"input":1000,"output":100,"cacheRead":0,"cacheWrite":0}}}`,
		`{"type":"compaction","id":"c1","timestamp":"` + t0.Add(time.Minute).Format(time.RFC3339) + `","usage":{"input":218697,"output":15620,"cacheRead":0,"cacheWrite":0}}`,
		`{"type":"usage","id":"f1","kind":"compaction_failed","timestamp":"` + t0.Add(2*time.Minute).Format(time.RFC3339) + `","usage":{"input":200358,"output":15478,"cacheRead":0,"cacheWrite":0}}`,
	}
	p := codexSessionFile(t, w, sess, rows...)
	// A duplicated artifact copy of the same session rows must not add facts.
	appendFile(t, filepath.Join(filepath.Dir(p), "subagent-artifacts", sess+"_worker_transcript.jsonl"), []byte(rows[0]), []byte(rows[1]), []byte(rows[2]), []byte(rows[3]))

	dir := syncDir(t, w)
	got := ledgerRows(t, dir, `SELECT response_id, model, channel, priced, coalesce(reason, ''), model_inferred, response_kind, input, output
	  FROM facts ORDER BY response_kind`)
	want := []string{
		`66666666-6666-4666-8666-666666666666:m1|gpt-6.3-astra|subscription|0||0|assistant|1000|100`,
		`66666666-6666-4666-8666-666666666666:c1|gpt-6.3-astra|subscription|0||1|compaction|218697|15620`,
		`66666666-6666-4666-8666-666666666666:f1|gpt-6.3-astra|subscription|0||1|compaction_failed|200358|15478`,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("facts:\n got %v\nwant %v", got, want)
	}
	if got := ledgerRows(t, dir, `SELECT count(*), sum(responses), sum(model_inferred) FROM run_totals`); !reflect.DeepEqual(got, []string{"1|3|2"}) {
		t.Errorf("run totals %v", got)
	}
	if _, err := os.Stat(p); err != nil {
		t.Fatal(err)
	}
}

// A failed compaction recorded on a metered route keeps its tokens but is not given an invented price.
func TestPiFailedCompactionIsNotPriced(t *testing.T) {
	w := tempDir(t)
	const sess = "77777777-7777-4777-8777-777777777777"
	codexSessionFile(t, w, sess,
		`{"type":"session","id":"`+sess+`","version":3,"cwd":"/w"}`,
		`{"type":"message","id":"m1","timestamp":"`+t0.Format(time.RFC3339)+`","message":{"role":"assistant","model":"global.openai.gpt-6.1-sol","provider":"amazon-bedrock","responseId":"resp-m1","stopReason":"stop","timestamp":`+itoa(t0.UnixMilli())+`,"usage":{"input":1000,"output":100,"cacheRead":0,"cacheWrite":0}}}`,
		`{"type":"usage","id":"f1","kind":"compaction_failed","timestamp":"`+t0.Add(time.Minute).Format(time.RFC3339)+`","usage":{"input":200358,"output":15478,"cacheRead":0,"cacheWrite":0}}`,
	)
	dir := syncDir(t, w)
	got := ledgerRows(t, dir, `SELECT model, channel, priced, coalesce(reason, ''), response_kind FROM facts WHERE response_kind = 'compaction_failed'`)
	if !reflect.DeepEqual(got, []string{"global.openai.gpt-6.1-sol|metered|0|failed-attempt|compaction_failed"}) {
		t.Errorf("failed compaction fact %v", got)
	}
}

func TestSyncTwiceKeepsCompactionFactsOnce(t *testing.T) {
	w := tempDir(t)
	const sess = "88888888-8888-4888-8888-888888888888"
	codexSessionFile(t, w, sess,
		`{"type":"session","id":"`+sess+`","version":3,"cwd":"/w"}`,
		`{"type":"compaction","id":"c1","timestamp":"`+t0.Format(time.RFC3339)+`","usage":{"input":10,"output":2,"cacheRead":0,"cacheWrite":0}}`,
	)
	dir := syncDir(t, w)
	s := openReal(t, dir)
	if _, err := syncReal(t, context.Background(), s, rootsOf(w)); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if got := ledgerRows(t, dir, `SELECT count(*), sum(input), sum(output) FROM facts`); !reflect.DeepEqual(got, []string{"1|10|2"}) {
		t.Errorf("facts after second sync %v", got)
	}
}

// A schema 13 ledger stores no response_kind, so a failed compaction that was priced before the upgrade
// learns its kind on the migration's transcript re-read and is repriced as an unpriced failed attempt.
func TestMigrateV13ToV14ResponseKindAndFailedCompactionRepricing(t *testing.T) {
	ctx := context.Background()
	w := tempDir(t)
	const sess = "99999999-9999-4999-8999-999999999999"
	codexSessionFile(t, w, sess,
		`{"type":"session","id":"`+sess+`","version":3,"cwd":"/w"}`,
		`{"type":"model_change","id":"mc1","timestamp":"`+t0.Format(time.RFC3339)+`","provider":"amazon-bedrock","modelId":"global.openai.gpt-6.1-sol"}`,
		`{"type":"usage","id":"f1","kind":"compaction_failed","timestamp":"`+t0.Add(time.Minute).Format(time.RFC3339)+`","usage":{"input":200358,"output":15478,"cacheRead":0,"cacheWrite":0}}`,
	)
	dir := realState(t)
	s := openReal(t, dir)
	if _, err := syncReal(t, ctx, s, rootsOf(w)); err != nil {
		t.Fatal(err)
	}
	s.Close()

	factQ := `SELECT response_id, response_kind, model, channel, priced, cost_pico, coalesce(reason, ''),
	  coalesce(rate_id, ''), route, route_assumed, duration_inferred, long_context, model_inferred FROM facts ORDER BY 1`
	wantFact := []string{sess + ":f1|compaction_failed|global.openai.gpt-6.1-sol|metered|0|0|failed-attempt|||0|0|0|1"}
	if got := ledgerRows(t, dir, factQ); !reflect.DeepEqual(got, wantFact) {
		t.Fatalf("v14 baseline facts %v", got)
	}

	// Make the ledger genuinely schema 13 and restore the stale price and rollups that predate the kind.
	rawExec(t, dir,
		`ALTER TABLE facts DROP COLUMN response_kind`,
		`UPDATE facts SET priced = 1, cost_pico = 12345, reason = NULL, rate_id = 'stale', route = 'stale',
		  route_assumed = 1, duration_inferred = 1, long_context = 1`,
		`UPDATE fact_price_history SET priced = 1, cost_pico = 12345, reason = NULL, rate_id = 'stale', route = 'stale',
		  route_assumed = 1, duration_inferred = 1, long_context = 1`,
		`UPDATE minute_usage SET cost_pico = 12345, unpriced = 0, route_assumed = 1, duration_inferred = 1`,
		`UPDATE run_totals SET cost_pico = 12345, unpriced = 0, route_assumed = 1, duration_inferred = 1`,
		`PRAGMA user_version = 13`,
	)
	if got := ledgerRows(t, dir, `SELECT priced, cost_pico, coalesce(reason, '') FROM facts`); !reflect.DeepEqual(got, []string{"1|12345|"}) {
		t.Fatalf("planted v13 fact %v", got)
	}

	s = openReal(t, dir)
	if got := ledgerRows(t, dir, `PRAGMA user_version`); !reflect.DeepEqual(got, []string{fmt.Sprintf("%d", ledger.SchemaVersion)}) {
		t.Fatalf("user_version after migration %v", got)
	}
	if got := ledgerRows(t, dir, `SELECT count(*) FROM pragma_table_info('facts') WHERE name = 'response_kind'`); !reflect.DeepEqual(got, []string{"1"}) {
		t.Fatalf("response_kind column after migration %v", got)
	}
	if got := ledgerRows(t, dir, `SELECT consumed, state FROM files`); !reflect.DeepEqual(got, []string{"0|behind"}) {
		t.Fatalf("cursor after migration %v", got)
	}
	if _, err := syncReal(t, ctx, s, rootsOf(w)); err != nil {
		t.Fatal(err)
	}
	s.Close()

	if got := ledgerRows(t, dir, factQ); !reflect.DeepEqual(got, wantFact) {
		t.Errorf("after migration and sync facts %v", got)
	}
	for _, table := range []string{"minute_usage", "run_totals"} {
		if got := ledgerRows(t, dir, `SELECT cost_pico, unpriced, route_assumed, duration_inferred FROM `+table); !reflect.DeepEqual(got, []string{"0|1|0|0"}) {
			t.Errorf("%s after repricing %v", table, got)
		}
	}
	if got := ledgerRows(t, dir, `SELECT priced, cost_pico, coalesce(reason, ''), coalesce(rate_id, ''), route FROM fact_price_history`); !reflect.DeepEqual(got,
		[]string{"0|0|failed-attempt||"}) {
		t.Errorf("price history after repricing %v", got)
	}
	verifyOK(t, openReader(t, dir))
}
