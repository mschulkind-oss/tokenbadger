package collect

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/ledgertest"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/wire"
)

const (
	copilotID   = "github-copilot"
	copilotSess = "33333333-3333-4333-8333-333333333333"
	goneSess    = "44444444-4444-4444-8444-444444444444"
)

// dropV6 turns a fresh ledger's tables back into schema 5's.
func dropV6() []string {
	q := []string{`ALTER TABLE facts DROP COLUMN response_kind`}
	for _, table := range []string{"minute_usage", "run_totals"} {
		for _, col := range []string{"sub_cost_pico", "sub_priced", "sub_unpriced"} {
			q = append(q, `ALTER TABLE `+table+` DROP COLUMN `+col)
		}
	}
	return q
}

// dropV5 turns a fresh ledger's tables back into schema 4's.
func dropV5() []string {
	return append(dropV6(), `ALTER TABLE facts DROP COLUMN model_inferred`, `ALTER TABLE minute_usage DROP COLUMN model_inferred`,
		`ALTER TABLE run_totals DROP COLUMN model_inferred`, `ALTER TABLE files DROP COLUMN carried_model`,
		`ALTER TABLE files DROP COLUMN carried_bedrock`, `ALTER TABLE files DROP COLUMN carried_provider`)
}

// blankProvider is as long as copilotID and reads as no recorded provider, so a file can gain the
// provider in place without changing its size or its first 4096 bytes.
var blankProvider = strings.Repeat(" ", len(copilotID))

func rawExec(t *testing.T, dir string, stmts ...string) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, ledger.FileName))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range stmts {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

// piCopilotFile writes a pi session whose one response names provider after a head of noise.
func piCopilotFile(t *testing.T, w, session, provider string) string {
	t.Helper()
	p := filepath.Join(piRoot(w), "--placeholder-project--", t0.Format("2006-01-02T15-04-05.000Z")+"_"+session+".jsonl")
	appendFile(t, p, ledgertest.PiHeader(session, "/w", "", t0), ledgertest.Noise(session, 5000),
		ledgertest.PiResponse("message", "r1", t0.Add(time.Second), "gpt-6.1-sol", provider, 1000, 500, 0, 0, "stop"))
	return p
}

// Facts a schema 3 ledger priced as metered for responses pi recorded as sent to Copilot are re-read
// after the schema 4 migration and become subscription; a fact whose file is gone stays as it was.
func TestMigrateV3RereadsPiProviders(t *testing.T) {
	ctx := context.Background()
	w := tempDir(t)
	live := piCopilotFile(t, w, copilotSess, blankProvider)
	gone := piCopilotFile(t, w, goneSess, blankProvider)
	dir := realState(t)
	s := openReal(t, dir)
	if _, err := syncReal(t, ctx, s, rootsOf(w)); err != nil {
		t.Fatal(err)
	}
	factsQ := `SELECT response_id, channel, priced, cost_pico > 0, route_assumed, other_provider FROM facts ORDER BY 1`
	metered := []string{copilotSess + ":r1|metered|1|1|1|", goneSess + ":r1|metered|1|1|1|"}
	if got := ledgerRows(t, dir, factsQ); !reflect.DeepEqual(got, metered) {
		t.Fatalf("as schema 3 read them %v", got)
	}
	goneFact := ledgerRows(t, dir, `SELECT id, harness, response_id, run_id, workspace, role, at_ms, model, wire_model, tier,
	  model_terminal, model_at_ms, bedrock, terminal, input, output, cache_read, cw5m, cw1h, cw_unsplit, priced,
	  cost_pico, reason, rate_id, catalog_revision, route, route_assumed, duration_inferred, long_context,
	  unknown_counter, claims, channel, other_provider, model_inferred FROM facts WHERE response_id = ?`, goneSess+":r1")

	// The live file now records its provider, in place; a plain sync does not re-read it, the gone one is gone.
	b, err := os.ReadFile(live)
	if err != nil {
		t.Fatal(err)
	}
	fi, _ := os.Stat(live)
	b = bytes.Replace(b, []byte(`"provider":"`+blankProvider+`"`), []byte(`"provider":"`+copilotID+`"`), 1)
	if err := os.WriteFile(live, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(live, fi.ModTime(), fi.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	if _, err := syncReal(t, ctx, s, rootsOf(w)); err != nil {
		t.Fatal(err)
	}
	if got := ledgerRows(t, dir, factsQ); !reflect.DeepEqual(got, metered) {
		t.Fatalf("control: a sync without the migration changed facts %v", got)
	}
	s.Close()
	rawExec(t, dir, append(dropV5(), `ALTER TABLE facts DROP COLUMN other_provider`, `PRAGMA user_version = 3`)...)

	s = openReal(t, dir)
	if got := ledgerRows(t, dir, `SELECT path = ?, consumed, state FROM files ORDER BY path = ?`, live, live); !reflect.DeepEqual(got,
		[]string{"0|5451|gone", "1|0|behind"}) {
		t.Errorf("cursors after migration %v", got)
	}
	if _, err := syncReal(t, ctx, s, rootsOf(w)); err != nil {
		t.Fatal(err)
	}
	s.Close()
	// The re-read Copilot response is priced at Copilot's rates, on the subscription side, with no assumed route.
	want := []string{copilotSess + ":r1|subscription|1|1|0|" + copilotID, goneSess + ":r1|metered|1|1|1|"}
	if got := ledgerRows(t, dir, factsQ); !reflect.DeepEqual(got, want) {
		t.Errorf("after migration and sync %v", got)
	}
	if got := ledgerRows(t, dir, `SELECT id, harness, response_id, run_id, workspace, role, at_ms, model, wire_model, tier,
	  model_terminal, model_at_ms, bedrock, terminal, input, output, cache_read, cw5m, cw1h, cw_unsplit, priced,
	  cost_pico, reason, rate_id, catalog_revision, route, route_assumed, duration_inferred, long_context,
	  unknown_counter, claims, channel, other_provider, model_inferred FROM facts WHERE response_id = ?`, goneSess+":r1"); !reflect.DeepEqual(got, goneFact) {
		t.Errorf("gone file's fact changed:\n%v\n%v", got, goneFact)
	}
	if got := ledgerRows(t, dir, `SELECT sum(responses), sum(sub_responses), sum(sub_output), sum(output), sum(unpriced), sum(sub_priced), sum(sub_unpriced) FROM run_totals`); !reflect.DeepEqual(got,
		[]string{"2|1|500|500|0|1|0"}) {
		t.Errorf("run totals %v", got)
	}
	if got := ledgerRows(t, dir, `SELECT value FROM meta WHERE key = 'backup_v3'`); !reflect.DeepEqual(got, []string{"copied"}) {
		t.Errorf("backup %v", got)
	}
	if _, err := os.Stat(filepath.Join(dir, ledger.FileName+".bak-v3")); err != nil {
		t.Errorf("backup file: %v", err)
	}
	verifyOK(t, openReader(t, dir))
}

const (
	carrySess = "66666666-6666-4666-8666-666666666666"
	carryKid  = "77777777-7777-4777-8777-777777777777"
	carryLong = "88888888-8888-4888-8888-888888888888"
	solModel  = "gpt-6.1-sol"
	lunaModel = "gpt-6-luna"
)

func piFile(w, session string) string {
	return filepath.Join(piRoot(w), "--placeholder-project--", t0.Format("2006-01-02T15-04-05.000Z")+"_"+session+".jsonl")
}

// summary is a pi compaction, branch-summary or usage row: usage, but no model and no provider.
func summary(kind, id string, sec int) []byte {
	return ledgertest.PiResponse(kind, id, t0.Add(time.Duration(sec)*time.Second), "", "", 100, 10, 0, 5000, "")
}

const carriedQ = `SELECT response_id, model, channel, priced, coalesce(reason, ''), model_inferred, other_provider FROM facts ORDER BY 1`

// A pi summary row takes the model and provider of the nearest earlier response of its file: across
// passes, within one pass of several read steps, after a model switch, and never from another file.
func TestPiCarriedModelAcrossPassesAndSteps(t *testing.T) {
	ctx := context.Background()
	w := tempDir(t)
	parent := piFile(w, carrySess)
	appendFile(t, parent, ledgertest.PiHeader(carrySess, "/w", "", t0),
		ledgertest.PiResponse("message", "m1", t0.Add(time.Second), solModel, "amazon-bedrock", 1000, 500, 0, 0, "stop"))
	// A child session is its own file and run: its summary has no earlier response to take a model from, and
	// the reply after it does not lend it one, though the reader decodes the file twice once its header names a parent.
	kid := filepath.Join(strings.TrimSuffix(parent, ".jsonl"), carryKid, "run-0", "session.jsonl")
	appendFile(t, kid, ledgertest.PiHeader(carryKid, "/w", parent, t0.Add(2*time.Second)), summary("compaction", "k1", 3),
		ledgertest.PiResponse("message", "k2", t0.Add(4*time.Second), solModel, "amazon-bedrock", 1000, 500, 0, 0, "stop"))
	// One pass reads this file in several steps; the summary's predecessor is in an earlier step of the same commit.
	long := piFile(w, carryLong)
	appendFile(t, long, ledgertest.PiHeader(carryLong, "/w", "", t0),
		ledgertest.PiResponse("message", "l1", t0.Add(time.Second), solModel, "amazon-bedrock", 1000, 500, 0, 0, "stop"),
		ledgertest.Noise(carryLong, StepBytes+1<<20), summary("branch_summary", "l2", 2))
	dir := realState(t)
	s := openReal(t, dir)
	if _, err := syncReal(t, ctx, s, rootsOf(w)); err != nil {
		t.Fatal(err)
	}
	// The next pass resumes the parent from its cursor; the predecessor was read and committed in the last one.
	appendFile(t, parent, summary("compaction", "c1", 4))
	if _, err := syncReal(t, ctx, s, rootsOf(w)); err != nil {
		t.Fatal(err)
	}
	appendFile(t, parent, ledgertest.PiResponse("message", "m2", t0.Add(5*time.Second), lunaModel, "github-copilot", 1000, 500, 0, 0, "stop"),
		summary("usage", "u1", 6), summary("branch_summary", "b1", 7))
	if _, err := syncReal(t, ctx, s, rootsOf(w)); err != nil {
		t.Fatal(err)
	}
	want := []string{
		carrySess + ":b1|" + lunaModel + "|subscription|1||1|github-copilot",
		carrySess + ":c1|" + solModel + "|metered|1||1|",
		carrySess + ":m1|" + solModel + "|metered|1||0|",
		carrySess + ":m2|" + lunaModel + "|subscription|1||0|github-copilot",
		carrySess + ":u1|" + lunaModel + "|subscription|1||1|github-copilot",
		carryKid + ":k1||metered|0|model-not-in-catalog|0|",
		carryKid + ":k2|" + solModel + "|metered|1||0|",
		carryLong + ":l1|" + solModel + "|metered|1||0|",
		carryLong + ":l2|" + solModel + "|metered|1||1|",
	}
	if got := ledgerRows(t, dir, carriedQ); !reflect.DeepEqual(got, want) {
		t.Errorf("facts\n%v\nwant\n%v", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if got := ledgerRows(t, dir, `SELECT carried_model, carried_bedrock, carried_provider FROM files WHERE path = ?`, parent); !reflect.DeepEqual(got,
		[]string{lunaModel + "|0|github-copilot"}) {
		t.Errorf("parent cursor carries %v", got)
	}
	r := openReader(t, dir)
	verifyOK(t, r)
	cov, err := r.Coverage(ctx, wire.CoverageQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if cov.Coverage.Responses.ModelInferred != 4 {
		t.Errorf("coverage %+v", cov.Coverage.Responses)
	}

	// Re-reading the parent from byte 0, as when its file is replaced, gives the same facts with the same ids.
	before := ledgerRows(t, dir, `SELECT * FROM facts ORDER BY id`)
	b, err := os.ReadFile(parent)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(parent+".new", b, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(parent+".new", parent); err != nil {
		t.Fatal(err)
	}
	res, err := syncReal(t, ctx, s, rootsOf(w))
	if err != nil {
		t.Fatal(err)
	}
	if res.BytesRead < int64(len(b)) {
		t.Fatalf("the replaced file was not re-read: %d bytes", res.BytesRead)
	}
	if got := ledgerRows(t, dir, `SELECT * FROM facts ORDER BY id`); !reflect.DeepEqual(got, before) {
		t.Errorf("re-read changed facts\n%v\n%v", got, before)
	}
	s.Close()
	verifyOK(t, r)
}

// A file replaced by new content is read from byte 0 with nothing carried: its new first response, a summary
// row, does not take the model the old content ended on.
func TestPiReplacedFileStartsWithoutCarriedModel(t *testing.T) {
	ctx := context.Background()
	w := tempDir(t)
	p := piFile(w, carrySess)
	appendFile(t, p, ledgertest.PiHeader(carrySess, "/w", "", t0),
		ledgertest.PiResponse("message", "m1", t0.Add(time.Second), lunaModel, "github-copilot", 1000, 500, 0, 0, "stop"))
	dir := realState(t)
	s := openReal(t, dir)
	defer s.Close()
	if _, err := syncReal(t, ctx, s, rootsOf(w)); err != nil {
		t.Fatal(err)
	}
	appendFile(t, p+".new", ledgertest.PiHeader(carrySess, "/w", "", t0), summary("compaction", "c9", 2),
		ledgertest.PiResponse("message", "m9", t0.Add(3*time.Second), solModel, "amazon-bedrock", 1000, 500, 0, 0, "stop"))
	if err := os.Rename(p+".new", p); err != nil {
		t.Fatal(err)
	}
	if _, err := syncReal(t, ctx, s, rootsOf(w)); err != nil {
		t.Fatal(err)
	}
	want := []string{
		carrySess + ":c9||metered|0|model-not-in-catalog|0|",
		carrySess + ":m1|" + lunaModel + "|subscription|1||0|github-copilot",
		carrySess + ":m9|" + solModel + "|metered|1||0|",
	}
	if got := ledgerRows(t, dir, carriedQ); !reflect.DeepEqual(got, want) {
		t.Errorf("facts\n%v\nwant\n%v", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	verifyOK(t, openReader(t, dir))
}

// A model_change row (the user switched models) moves the carried model: a compaction after a switch from
// Copilot to a Bedrock model, before any reply on it, runs on the Bedrock model and is metered.
func TestPiModelChangeMovesCarriedModel(t *testing.T) {
	ctx := context.Background()
	w := tempDir(t)
	p := piFile(w, carrySess)
	appendFile(t, p, ledgertest.PiHeader(carrySess, "/w", "", t0),
		ledgertest.PiResponse("message", "m1", t0.Add(time.Second), lunaModel, "github-copilot", 1000, 500, 0, 0, "stop"),
		[]byte(`{"type":"model_change","id":"mc1","parentId":"m1","timestamp":"`+t0.Add(2*time.Second).Format(time.RFC3339Nano)+
			`","provider":"amazon-bedrock","modelId":"`+solModel+`"}`),
		summary("compaction", "c1", 3))
	dir := realState(t)
	s := openReal(t, dir)
	defer s.Close()
	if _, err := syncReal(t, ctx, s, rootsOf(w)); err != nil {
		t.Fatal(err)
	}
	want := []string{
		carrySess + ":c1|" + solModel + "|metered|1||1|",
		carrySess + ":m1|" + lunaModel + "|subscription|1||0|github-copilot",
	}
	if got := ledgerRows(t, dir, carriedQ); !reflect.DeepEqual(got, want) {
		t.Errorf("facts\n%v\nwant\n%v", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	verifyOK(t, openReader(t, dir))
}

// carryHistory writes a pi session whose message, past a head of noise, names model, followed by a compaction.
func carryHistory(t *testing.T, w, model string) string {
	t.Helper()
	p := piFile(w, carrySess)
	appendFile(t, p, ledgertest.PiHeader(carrySess, "/w", "", t0), ledgertest.Noise(carrySess, 5000),
		ledgertest.PiResponse("message", "m1", t0.Add(time.Second), model, "amazon-bedrock", 1000, 500, 0, 0, "stop"),
		summary("compaction", "c1", 2))
	return p
}

// A ledger whose summary facts were stored without a model, at schema 3 or 4, attributes them after the
// migration's single re-read.
func TestMigrateAttributesCarriedModels(t *testing.T) {
	blankModel := strings.Repeat(" ", len(solModel))
	for _, tt := range []struct {
		name string
		from int
		drop []string
	}{
		{"from 4", 4, dropV5()},
		{"from 3", 3, append(dropV5(), `ALTER TABLE facts DROP COLUMN other_provider`)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			w := tempDir(t)
			// As first read, the predecessor names no model, so the summary is stored without one.
			p := carryHistory(t, w, blankModel)
			dir := realState(t)
			s := openReal(t, dir)
			if _, err := syncReal(t, ctx, s, rootsOf(w)); err != nil {
				t.Fatal(err)
			}
			old := []string{carrySess + ":c1||metered|0|model-not-in-catalog|0|", carrySess + ":m1|" + blankModel + "|metered|0|model-not-in-catalog|0|"}
			if got := ledgerRows(t, dir, carriedQ); !reflect.DeepEqual(got, old) {
				t.Fatalf("first read %v", got)
			}
			// The file gains the model in place, past its head, at the same size and time: a plain sync reads nothing.
			b, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			fi, _ := os.Stat(p)
			b = bytes.Replace(b, []byte(`"model":"`+blankModel+`"`), []byte(`"model":"`+solModel+`"`), 1)
			if err := os.WriteFile(p, b, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(p, fi.ModTime(), fi.ModTime()); err != nil {
				t.Fatal(err)
			}
			if _, err := syncReal(t, ctx, s, rootsOf(w)); err != nil {
				t.Fatal(err)
			}
			if got := ledgerRows(t, dir, carriedQ); !reflect.DeepEqual(got, old) {
				t.Fatalf("control: a sync without the migration changed facts %v", got)
			}
			s.Close()
			rawExec(t, dir, append(tt.drop, fmt.Sprintf(`PRAGMA user_version = %d`, tt.from))...)

			s = openReal(t, dir)
			defer s.Close()
			if got := ledgerRows(t, dir, `SELECT consumed, state FROM files`); !reflect.DeepEqual(got, []string{"0|behind"}) {
				t.Errorf("cursor after migration %v", got)
			}
			res, err := syncReal(t, ctx, s, rootsOf(w))
			if err != nil {
				t.Fatal(err)
			}
			// History is re-read once, even across two migrations that each reset the cursor.
			if size := int64(len(b)); res.BytesRead < size || res.BytesRead >= 2*size {
				t.Errorf("read %d bytes of a %d byte file", res.BytesRead, size)
			}
			want := []string{carrySess + ":c1|" + solModel + "|metered|1||1|", carrySess + ":m1|" + solModel + "|metered|1||0|"}
			if got := ledgerRows(t, dir, carriedQ); !reflect.DeepEqual(got, want) {
				t.Errorf("after migration and sync %v", got)
			}
			if got := ledgerRows(t, dir, `SELECT sum(responses), sum(model_inferred), sum(unpriced) FROM run_totals`); !reflect.DeepEqual(got,
				[]string{"2|1|0"}) {
				t.Errorf("run totals %v", got)
			}
			if _, err := os.Stat(filepath.Join(dir, fmt.Sprintf("%s.bak-v%d", ledger.FileName, tt.from))); err != nil {
				t.Errorf("backup file: %v", err)
			}
			verifyOK(t, openReader(t, dir))
		})
	}
}
