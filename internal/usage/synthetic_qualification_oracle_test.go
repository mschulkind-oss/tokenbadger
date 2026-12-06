package usage

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/bedrock-spend/bridge"
	"github.com/mschulkind-oss/tokenbadger/internal/collector"
	config "github.com/mschulkind-oss/tokenbadger/internal/discovery"
	_ "modernc.org/sqlite"
)

type syntheticMetadataOracle struct {
	Sources []struct {
		Path    string         `json:"path"`
		Records int64          `json:"records"`
		Record  map[string]any `json:"record"`
	} `json:"sources"`
	Summary map[string]int64 `json:"summary"`
}

// This bounded adapter parity test consumes Python/closed-form expectations;
// it is not the ordinary-process scale qualification or a performance receipt.
func TestSyntheticQualificationOracleParity(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("synthetic qualification generator requires Python 3")
	}
	parent := t.TempDir()
	output := filepath.Join(parent, "synthetic")
	tool, err := filepath.Abs("../../tools/synthetic_qualification.py")
	if err != nil {
		t.Fatal(err)
	}
	command := exec.Command("python3", tool, "generate", "--owned-parent", parent, "--output", output, "--seed", "17", "--sources", "8", "--records", "2")
	command.Env = append(os.Environ(), "PYTHONDONTWRITEBYTECODE=1")
	if result, err := command.CombinedOutput(); err != nil {
		t.Fatalf("generate tiny synthetic fixture: %v: %s", err, result)
	}
	for _, action := range []string{"initial", "append", "rewrite", "delete", "restore", "late-source"} {
		t.Run(action, func(t *testing.T) {
			if action != "initial" {
				command := exec.Command("python3", tool, "mutate", "--output", output, action)
				command.Env = append(os.Environ(), "PYTHONDONTWRITEBYTECODE=1")
				if result, err := command.CombinedOutput(); err != nil {
					t.Fatalf("mutate tiny synthetic fixture: %v: %s", err, result)
				}
			}
			assertSyntheticQualificationOracle(t, output, filepath.Join(parent, action, "usage.sqlite"))
		})
	}
}

func assertSyntheticQualificationOracle(t *testing.T, output, database string) {
	t.Helper()
	producer := filepath.Join(output, "producers")
	var oracle struct {
		Sources []struct {
			Path     string `json:"path"`
			Frontier int64  `json:"frontier"`
		} `json:"sources"`
		Summary struct {
			Observed            Observed             `json:"observed"`
			Pricing             Pricing              `json:"pricing"`
			IndependentEvidence *IndependentEvidence `json:"independentEvidence"`
		} `json:"summary"`
	}
	readSyntheticQualificationJSON(t, filepath.Join(output, "oracle.json"), &oracle)
	rootSet := map[string]bool{}
	var manifest struct {
		Specs          []struct{ Path string } `json:"specs"`
		MetadataOracle syntheticMetadataOracle `json:"metadataOracle"`
		Dimensions     struct {
			MetadataRecords int64 `json:"metadataRecords"`
		} `json:"dimensions"`
	}
	readSyntheticQualificationJSON(t, filepath.Join(output, "manifest.json"), &manifest)
	for _, spec := range manifest.Specs {
		// Deletion leaves its empty workspace marker/topology in place.
		if prefix, _, ok := strings.Cut(spec.Path, "/.yolo/"); ok {
			rootSet[filepath.Join(producer, filepath.FromSlash(prefix))] = true
		}
	}
	var bytes int64
	for _, source := range oracle.Sources {
		bytes += source.Frontier
	}
	var roots []collector.Root
	for workspace := range rootSet {
		roots = append(roots, collector.Root{Kind: collector.WorkspaceRegistration, Workspace: workspace, Path: filepath.Join(workspace, collector.RelativeRoot), Name: filepath.Base(workspace)})
	}
	sort.Slice(roots, func(i, j int) bool { return roots[i].Workspace < roots[j].Workspace })
	profile, err := config.Load(filepath.Join(output, "profile.json"))
	if err != nil {
		t.Fatal(err)
	}
	profile.StateDir = filepath.Dir(database)
	inventory := collector.DiscoverySnapshot{}
	for i := 0; i < 32; i++ {
		inventory, err = profile.Discover(context.Background(), inventory)
		if err != nil {
			t.Fatal(err)
		}
		if inventory.Complete {
			break
		}
	}
	if !inventory.Complete || len(inventory.Roots) != len(roots) {
		t.Fatalf("ordinary non-Git collection topology differs: got=%+v want=%+v", inventory, roots)
	}
	for _, root := range inventory.Roots {
		if !rootSet[root.Workspace] {
			t.Fatalf("ordinary discovery admitted a decoy workspace: %s", root.Workspace)
		}
	}
	o := Options{Database: database, Inventory: func() collector.DiscoverySnapshot { return inventory.Clone() }, Now: func() time.Time { return time.Date(2026, 10, 10, 0, 0, 0, 0, time.UTC) }}
	state, err := Refresh(context.Background(), nil, o)
	if err != nil || !state.Complete || state.BytesCommitted != bytes || state.FilesPending != 0 {
		t.Fatalf("synthetic complete source cohort: state=%+v bytes=%d err=%v", state, bytes, err)
	}
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: database, RawQuery: "mode=ro"}).String())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var acceptedMetadata int64
	if err := db.QueryRow("SELECT count(*) FROM claude_metadata_records").Scan(&acceptedMetadata); err != nil {
		t.Fatal(err)
	}
	if acceptedMetadata != manifest.Dimensions.MetadataRecords {
		t.Fatalf("metadata family coverage: accepted=%d expected=%d (positive source frontiers are insufficient)", acceptedMetadata, manifest.Dimensions.MetadataRecords)
	}
	if err := compareSyntheticMetadataOracle(db, producer, manifest.MetadataOracle); err != nil {
		t.Fatal(err)
	}
	frontiers := map[string]int64{}
	for _, source := range oracle.Sources {
		frontiers[filepath.Join(producer, filepath.FromSlash(source.Path))] = source.Frontier
	}
	cursors, err := db.Query("SELECT path,state FROM sources UNION ALL SELECT path,state FROM claude_metadata_sources")
	if err != nil {
		t.Fatal(err)
	}
	for cursors.Next() {
		var path, raw string
		if err := cursors.Scan(&path, &raw); err != nil {
			t.Fatal(err)
		}
		var cursor struct {
			Cursor int64
			Meta   struct{ Size int64 }
		}
		if err := json.Unmarshal([]byte(raw), &cursor); err != nil {
			t.Fatal(err)
		}
		frontier, ok := frontiers[path]
		if !ok || cursor.Cursor != frontier || cursor.Meta.Size != frontier {
			t.Fatalf("synthetic source frontier mismatch: %s %+v expected=%d registered=%t", path, cursor, frontier, ok)
		}
		delete(frontiers, path)
	}
	if err := cursors.Err(); err != nil {
		t.Fatal(err)
	}
	if err := cursors.Close(); err != nil {
		t.Fatal(err)
	}
	if len(frontiers) != 0 {
		t.Fatalf("synthetic committed cohort missing sources: %v", frontiers)
	}
	snapshot, _, err := ReadReport(context.Background(), nil, o)
	if err != nil {
		t.Fatal(err)
	}
	window := snapshot.Windows.AllTime
	if !reflect.DeepEqual(window.Observed, oracle.Summary.Observed) || !reflect.DeepEqual(window.Pricing, oracle.Summary.Pricing) || !reflect.DeepEqual(window.IndependentEvidence, oracle.Summary.IndependentEvidence) {
		got, _ := json.Marshal(window)
		want, _ := json.Marshal(oracle.Summary)
		t.Fatalf("independent synthetic summary mismatch: got=%s want=%s", got, want)
	}
	rowsFile, err := os.Open(filepath.Join(output, "rows.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer rowsFile.Close()
	decoder := json.NewDecoder(rowsFile)
	engine, err := bridge.OpenReadOnly(context.Background(), database)
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	count := 0
	err = engine.VisitUsage(context.Background(), bridge.UsageQuery{}, func(row bridge.UsageRow) error {
		var expected map[string]any
		if err := decoder.Decode(&expected); err != nil {
			return err
		}
		// The exact ordinary-scale wire row, projected without normalization.
		actual := map[string]any{
			"identity": row.Event.EventID, "evidenceRole": row.EvidenceRole, "agent": row.Event.Agent, "kind": row.Event.Kind,
			"entryId": row.Event.EntryID, "responseId": row.Event.ResponseID, "requestId": row.Event.RequestID,
			"sourcePath": row.Event.SourcePath, "provider": row.Event.Provider, "model": row.Event.Model, "timestamp": row.Event.Timestamp,
			"tokens":      map[string]any{"input": row.Event.Tokens.Input, "output": row.Event.Tokens.Output, "cacheRead": row.Event.Tokens.CacheRead, "cacheWrite": row.Event.Tokens.CacheWrite},
			"lineageRoot": row.Event.LineageRoot, "lineageMissing": row.Event.LineageMissing,
			"priceStatus": row.Price.Status, "knownCostUSD": row.Price.KnownCostUSD, "costUSD": row.Price.CostUSD,
			"currency": row.Price.Currency, "listEstimate": row.Price.ListEstimate, "reasons": append([]string{}, row.Price.Reasons...),
			"unpricedTokens": row.Price.UnpricedTokens, "warnings": append([]string{}, row.Event.Warnings...),
		}
		encoded, err := json.Marshal(actual)
		if err != nil {
			return err
		}
		var projected map[string]any
		if err := json.Unmarshal(encoded, &projected); err != nil {
			return err
		}
		if !reflect.DeepEqual(projected, expected) {
			want, _ := json.Marshal(expected)
			t.Fatalf("synthetic row %d mismatch: got=%s want=%s", count, encoded, want)
		}
		count++
		return nil
	})
	var trailing map[string]any
	trailingErr := decoder.Decode(&trailing)
	wantCount := oracle.Summary.Observed.Events + oracle.Summary.IndependentEvidence.Operations
	if err != nil || int64(count) != wantCount || trailingErr != io.EOF {
		t.Fatalf("synthetic complete semantic cohort: rows=%d want=%d err=%v trailing=%v", count, wantCount, err, trailingErr)
	}
}

func readSyntheticQualificationJSON(t *testing.T, path string, into any) {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(content, into); err != nil {
		t.Fatal(err)
	}
}

// Accepted facts, unmatched diagnostics and key counts are metadata semantics;
// positive cursors alone cannot prove family admission or provider transport.
func compareSyntheticMetadataOracle(db *sql.DB, producer string, expected syntheticMetadataOracle) error {
	if len(expected.Sources) == 0 || expected.Summary["records"] == 0 {
		return fmt.Errorf("missing independent metadata admission oracle")
	}
	templates := map[string]map[string]any{}
	remaining := map[string]int64{}
	seen := map[string]int64{}
	offsets := map[string]int64{}
	diagnostics := map[string]map[int64]bool{}
	for _, source := range expected.Sources {
		path := filepath.Join(producer, filepath.FromSlash(source.Path))
		templates[path] = source.Record
		remaining[path] = source.Records
		diagnostics[path] = map[int64]bool{}
	}
	rows, err := db.Query("SELECT path,offset,fact FROM claude_metadata_records ORDER BY path,offset")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var path, raw string
		var offset int64
		if err := rows.Scan(&path, &offset, &raw); err != nil {
			return err
		}
		template, ok := templates[path]
		if !ok || remaining[path] <= 0 {
			return fmt.Errorf("unexpected accepted metadata fact: %s:%d", path, offset)
		}
		seen[path]++
		want := map[string]any{}
		for key, value := range template {
			want[key] = value
		}
		want["sequence"] = float64(seen[path])
		want["request_id"] = fmt.Sprintf("unjoined-%09d", seen[path])
		var got map[string]any
		if err := json.Unmarshal([]byte(raw), &got); err != nil {
			return err
		}
		if offset != offsets[path] || !reflect.DeepEqual(got, want) {
			return fmt.Errorf("accepted metadata fact mismatch at %s:%d: got=%s want=%v offset=%d", path, offset, raw, want, offsets[path])
		}
		wire, err := json.Marshal(want)
		if err != nil {
			return err
		}
		offsets[path] += int64(len(wire) + 1)
		remaining[path]--
		diagnostics[path][offset] = true
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for path, count := range remaining {
		if count != 0 {
			return fmt.Errorf("metadata family admission incomplete: %s missing=%d", path, count)
		}
	}
	var rawSummary string
	if err := db.QueryRow("SELECT value FROM settings WHERE key='claude_metadata_summary'").Scan(&rawSummary); err != nil {
		return err
	}
	var summary map[string]any
	if err := json.Unmarshal([]byte(rawSummary), &summary); err != nil {
		return err
	}
	for key, value := range expected.Summary {
		if summary[key] != float64(value) {
			return fmt.Errorf("metadata summary %s: got=%v want=%d", key, summary[key], value)
		}
	}
	diags, err := db.Query("SELECT path,offset,code FROM claude_metadata_diagnostics ORDER BY path,offset,code")
	if err != nil {
		return err
	}
	defer diags.Close()
	for diags.Next() {
		var path, code string
		var offset int64
		if err := diags.Scan(&path, &offset, &code); err != nil {
			return err
		}
		if code != "claude-metadata-unmatched" || !diagnostics[path][offset] {
			return fmt.Errorf("unexpected metadata diagnostic: %s:%d %s", path, offset, code)
		}
		delete(diagnostics[path], offset)
	}
	if err := diags.Err(); err != nil {
		return err
	}
	for path, pending := range diagnostics {
		if len(pending) != 0 {
			return fmt.Errorf("missing unmatched intent diagnostics: %s %v", path, pending)
		}
	}
	return nil
}

func TestSyntheticQualificationMetadataInvalidRecordsCannotQualify(t *testing.T) {
	cases := []struct {
		name, family string
		corrupt      func(map[string]any)
	}{
		{"legacy-timestamp-no-milliseconds", "legacy-v1", func(r map[string]any) { r["captured_at"] = "2026-10-08T12:00:00Z" }},
		{"generic-timestamp-offset", "generic-v1", func(r map[string]any) { r["captured_at"] = "2026-10-08T12:00:00+00:00" }},
		{"legacy-flags-incomplete", "legacy-v1", func(r map[string]any) { delete(r["flags"].(map[string]any), "CLAUDE_CODE_USE_VERTEX") }},
		{"generic-flag-invalid-value", "generic-v1", func(r map[string]any) { r["flags"].(map[string]any)["CLAUDE_CODE_USE_BEDROCK"] = "true" }},
		{"legacy-endpoints-incomplete", "legacy-v1", func(r map[string]any) { delete(r["endpoint_overrides"].(map[string]any), "AWS_ENDPOINT_URL") }},
		{"generic-endpoint-invalid-value", "generic-v1", func(r map[string]any) { r["endpoint_overrides"].(map[string]any)["AWS_ENDPOINT_URL"] = "off" }},
		{"generic-host-managed-invalid-off", "generic-v1", func(r map[string]any) {
			r["flags"].(map[string]any)["CLAUDE_CODE_PROVIDER_MANAGED_BY_HOST"] = "off"
		}},
		{"generic-provider-intent-mismatch", "generic-v1", func(r map[string]any) {
			r["provider"] = "google-vertex-ai"
		}},
		{"generic-producer-missing", "generic-v1", func(r map[string]any) { delete(r, "producer") }},
		{"generic-producer-wrong", "generic-v1", func(r map[string]any) { r["producer"] = "synthetic" }},
		{"legacy-producer-forbidden", "legacy-v1", func(r map[string]any) { r["producer"] = "claude-code" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			parent := t.TempDir()
			output := filepath.Join(parent, "synthetic")
			tool, err := filepath.Abs("../../tools/synthetic_qualification.py")
			if err != nil {
				t.Fatal(err)
			}
			command := exec.Command("python3", tool, "generate", "--owned-parent", parent, "--output", output, "--seed", "17", "--sources", "8", "--records", "2")
			command.Env = append(os.Environ(), "PYTHONDONTWRITEBYTECODE=1")
			if result, err := command.CombinedOutput(); err != nil {
				t.Fatalf("generate: %v %s", err, result)
			}
			var manifest struct {
				Sources        []struct{ Path, Family string }
				MetadataOracle syntheticMetadataOracle `json:"metadataOracle"`
				Summary        struct {
					Observed            Observed
					Pricing             Pricing
					IndependentEvidence *IndependentEvidence
				}
			}
			readSyntheticQualificationJSON(t, filepath.Join(output, "manifest.json"), &manifest)
			producer := filepath.Join(output, "producers")
			path := ""
			for _, source := range manifest.Sources {
				if source.Family == tc.family {
					path = filepath.Join(producer, filepath.FromSlash(source.Path))
					break
				}
			}
			if path == "" {
				t.Fatal("missing metadata family")
			}
			content, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			first, rest, ok := strings.Cut(string(content), "\n")
			if !ok {
				t.Fatal("missing record boundary")
			}
			var record map[string]any
			if err := json.Unmarshal([]byte(first), &record); err != nil {
				t.Fatal(err)
			}
			tc.corrupt(record)
			invalid, err := json.Marshal(record)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, append(append(invalid, '\n'), []byte(rest)...), 0600); err != nil {
				t.Fatal(err)
			}
			profile, err := config.Load(filepath.Join(output, "profile.json"))
			if err != nil {
				t.Fatal(err)
			}
			profile.StateDir = filepath.Join(parent, "state")
			inventory := collector.DiscoverySnapshot{}
			for i := 0; i < 32 && !inventory.Complete; i++ {
				inventory, err = profile.Discover(context.Background(), inventory)
				if err != nil {
					t.Fatal(err)
				}
			}
			if !inventory.Complete {
				t.Fatal("incomplete fixture discovery")
			}
			database := filepath.Join(profile.StateDir, "usage.sqlite")
			o := Options{Database: database, Inventory: func() collector.DiscoverySnapshot { return inventory.Clone() }}
			state, err := Refresh(context.Background(), nil, o)
			if err != nil || !state.Complete {
				t.Fatalf("refresh: %+v %v", state, err)
			}
			db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: database, RawQuery: "mode=ro"}).String())
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			var accepted, invalidCount int
			if err := db.QueryRow("SELECT count(*) FROM claude_metadata_records").Scan(&accepted); err != nil {
				t.Fatal(err)
			}
			if accepted != 5 {
				t.Fatalf("invalid metadata admitted or valid coverage lost: accepted=%d want=5", accepted)
			}
			if err := db.QueryRow("SELECT count(*) FROM claude_metadata_diagnostics WHERE path=? AND offset=0 AND code='claude-metadata-invalid-record'", path).Scan(&invalidCount); err != nil {
				t.Fatal(err)
			}
			if invalidCount != 1 {
				t.Fatalf("invalid-record diagnostic missing: %d", invalidCount)
			}
			var unmatched, diagnosticCount int
			if err := db.QueryRow("SELECT count(*),sum(code='claude-metadata-unmatched') FROM claude_metadata_diagnostics").Scan(&diagnosticCount, &unmatched); err != nil {
				t.Fatal(err)
			}
			if diagnosticCount != 6 || unmatched != 5 {
				t.Fatalf("invalid versus unjoined intent diagnostics: total=%d unmatched=%d", diagnosticCount, unmatched)
			}
			var metadataSummary string
			if err := db.QueryRow("SELECT value FROM settings WHERE key='claude_metadata_summary'").Scan(&metadataSummary); err != nil {
				t.Fatal(err)
			}
			var metadataCounts map[string]any
			if err := json.Unmarshal([]byte(metadataSummary), &metadataCounts); err != nil {
				t.Fatal(err)
			}
			for key, want := range map[string]float64{"records": 5, "joinable_records": 5, "unjoinable_records": 0, "unmatched_keys": 5, "matched_keys": 0} {
				if metadataCounts[key] != want {
					t.Fatalf("invalid metadata summary %s: got=%v want=%v", key, metadataCounts[key], want)
				}
			}
			if err := compareSyntheticMetadataOracle(db, producer, manifest.MetadataOracle); err == nil {
				t.Fatal("invalid metadata silently qualified all-family oracle")
			}
			snapshot, _, err := ReadReport(context.Background(), nil, o)
			if err != nil {
				t.Fatal(err)
			}
			window := snapshot.Windows.AllTime
			if !reflect.DeepEqual(window.Observed, manifest.Summary.Observed) || !reflect.DeepEqual(window.Pricing, manifest.Summary.Pricing) || !reflect.DeepEqual(window.IndependentEvidence, manifest.Summary.IndependentEvidence) {
				t.Fatal("unjoined intent changed observed provider usage/prices or independent evidence")
			}
		})
	}
}
