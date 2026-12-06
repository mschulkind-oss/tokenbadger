package spend

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func cloudUsageFixture(t *testing.T) []map[string]any {
	t.Helper()
	wire, err := os.ReadFile("testdata/cloud-usage-requests.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	var rows []map[string]any
	for _, line := range bytes.Split(bytes.TrimSpace(wire), []byte("\n")) {
		var row map[string]any
		if err := json.Unmarshal(line, &row); err != nil {
			t.Fatal(err)
		}
		rows = append(rows, row)
	}
	return rows
}

func TestCloudUsageActualProducerParser(t *testing.T) {
	for i, row := range cloudUsageFixture(t) {
		if _, code := parseClaudeMetadata([]byte(encode(row))); code != "" {
			t.Fatalf("actual dotfiles producer row %d rejected: %s", i+1, code)
		}
	}
	cases := map[string]func(map[string]any){
		"wrong-producer":    func(r map[string]any) { r["producer"] = "other" },
		"relative-provider": func(r map[string]any) { r["provider"] = "non-bedrock" },
		"arn-model":         func(r map[string]any) { r["telemetry_model"] = "ARN:resource" },
		"extra-field":       func(r map[string]any) { r["payload"] = "must-not-persist" },
		"reserved-route":    func(r map[string]any) { r["route"] = "global" },
		"host-off":          func(r map[string]any) { r["flags"].(map[string]any)["CLAUDE_CODE_PROVIDER_MANAGED_BY_HOST"] = "off" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			r := cloudUsageFixture(t)[1]
			mutate(r)
			if _, code := parseClaudeMetadata([]byte(encode(r))); code == "" {
				t.Fatal("accepted invalid generic record")
			}
		})
	}
	r := cloudUsageFixture(t)[0]
	r["telemetry_model"] = "Vendor.Model_1[large]"
	if _, code := parseClaudeMetadata([]byte(encode(r))); code != "" {
		t.Fatalf("generic bounded model ID rejected: %s", code)
	}
}

func TestCloudUsageDiscoveryJoinAndNoop(t *testing.T) {
	e, cfg, repo, db := testEngine(t, 2)
	p := filepath.Join(repo, ".yolo/home/claude/projects/a.jsonl")
	rows := cloudUsageFixture(t)
	writeRows(t, p)
	for i, r := range rows[:9] {
		transcript := joinedClaude("msg_cloud_"+r["request_id"].(string), r["request_id"].(string), i+1)
		transcript["sessionId"] = "Session_1"
		if i == 1 {
			transcript["provider"] = "google-vertex-ai"
		}
		appendRow(t, p, transcript)
	}
	mustUpdate(t, e, cfg)
	journal := filepath.Join(repo, ".yolo/home/claude/projects/.cloud-usage/claude-v1/a.jsonl")
	writeRows(t, journal)
	for _, r := range rows {
		appendRow(t, journal, r)
	}
	s := mustUpdate(t, e, cfg)
	if s.FilesOpened != 0 || s.ObservationsDecoded != 0 || s.RequestsReselected != 0 || s.RequestsRepriced != 9 || s.ClaudeMetadataScan == nil || s.ClaudeMetadataScan.FilesOpened != 1 {
		t.Fatalf("generic journal must be a metadata-only delta: %+v", s)
	}
	ps, err := e.Prices(testContext)
	if err != nil {
		t.Fatal(err)
	}
	for i, provider := range []string{"amazon-bedrock", "google-vertex-ai", "azure-ai-foundry"} {
		price := ps["claude:msg_cloud_synthetic-"+string(rune('1'+i))]
		want := "excluded"
		if i == 0 {
			want = "priced"
		}
		if price.Status != want || price.BillingMetadata == nil || str(price.BillingMetadata.Provider) != provider || str(price.BillingMetadata.Records[0].Provider) != provider {
			t.Fatalf("provider identity/pricing: %+v, want %s/%s", price, provider, want)
		}
	}
	r := mustReport(t, e, ReportQuery{})
	if r.ClaudeMetadata == nil || r.ClaudeMetadata.Records != 10 || r.ClaudeMetadata.MatchedKeys != 9 || r.ClaudeMetadata.UnjoinableRecords != 1 || r.Today.BillingEvidence["non_bedrock_requests"] != 2 {
		t.Fatalf("generic coverage: %+v", r)
	}
	for _, warning := range s.Warnings {
		if strings.Contains(warning.Path, ".cloud-usage") && warning.Code == "malformed-line" {
			t.Fatal("journal was parsed as transcript")
		}
	}
	assertMetadataNoop(t, mustUpdate(t, e, cfg))
	e.Close()
	e, err = Open(testContext, db, Options{2})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	assertMetadataNoop(t, mustUpdate(t, e, cfg))
	// A missing producer is valid only for the separate legacy record family.
	raw := rows[0]
	delete(raw, "producer")
	raw["request_id"] = "no-producer"
	appendRow(t, journal, raw)
	mustUpdate(t, e, cfg)
	if got := mustReport(t, e, ReportQuery{}).ClaudeMetadata.Records; got != 10 {
		t.Fatalf("accepted legacy row in generic namespace: %d", got)
	}
}

func TestCloudUsageNamespacesDoNotAlias(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 1)
	defer e.Close()
	generic := cloudUsageFixture(t)[0]
	legacy := cloudUsageFixture(t)[0]
	delete(legacy, "producer")
	writeRows(t, metadataPath(repo), generic)
	writeRows(t, filepath.Join(repo, ".yolo/home/claude/projects/.cloud-usage/claude-v1/a.jsonl"), legacy)
	mustUpdate(t, e, cfg)
	m := mustReport(t, e, ReportQuery{}).ClaudeMetadata
	if m == nil || m.Records != 0 {
		t.Fatalf("accepted record under the other family's namespace: %+v", m)
	}
}
