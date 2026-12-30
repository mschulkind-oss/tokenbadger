package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/provider"
	"github.com/mschulkind-oss/tokenbadger/internal/quota"
)

func TestDoctorCommand(t *testing.T) {
	out := &bytes.Buffer{}
	diag := &bytes.Buffer{}

	code := runDoctor([]string{}, out, diag)
	if code != 0 && code != 1 {
		t.Fatalf("expected doctor exit code 0 or 1, got %d (diag: %s)", code, diag.String())
	}
	output := out.String()
	if !strings.Contains(output, "tokenbadger doctor") {
		t.Fatalf("expected doctor header in output, got: %s", output)
	}
	if !strings.Contains(output, "Runtime Environment") {
		t.Fatalf("expected Runtime Environment check in output")
	}
	if !strings.Contains(output, "Go Toolchain") {
		t.Fatalf("expected Go Toolchain check in output")
	}
	if !strings.Contains(output, "Plan Registry") {
		t.Fatalf("expected Plan Registry check in output")
	}

	// Test --json flag
	out.Reset()
	diag.Reset()
	code = runDoctor([]string{"--json"}, out, diag)
	var rep DoctorReport
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("failed to parse json output: %v", err)
	}
	// Exit-code convention: 1 iff a check failed. Historical unmarked
	// gap-recovery edges fail the continuity audit honestly, so ambient
	// logs with pre-marker rows yield 1 by design, not by bug.
	wantCode := 0
	if rep.Failed > 0 {
		wantCode = 1
	}
	if code != wantCode {
		t.Fatalf("expected doctor --json exit code %d for %d failed checks, got %d", wantCode, rep.Failed, code)
	}
	foundContinuity := false
	for _, c := range rep.Checks {
		if c.Name == "Edge Continuity Audit" {
			foundContinuity = true
		}
	}
	if !foundContinuity {
		t.Fatalf("expected Edge Continuity Audit check in report")
	}
	if rep.Passed == 0 {
		t.Fatalf("expected at least one passed check in report, got %d", rep.Passed)
	}
	if len(rep.Checks) == 0 {
		t.Fatalf("expected checks list in report")
	}
}

func TestTopLevelDoctorAndServiceRouting(t *testing.T) {
	out := &bytes.Buffer{}
	diag := &bytes.Buffer{}

	// Test top-level doctor routing through run()
	code := run([]string{"doctor", "--json"}, out, diag, provider.Reader{})
	var routed DoctorReport
	if err := json.Unmarshal(out.Bytes(), &routed); err != nil {
		t.Fatalf("failed to parse routed json report: %v", err)
	}
	wantRouted := 0
	if routed.Failed > 0 {
		wantRouted = 1
	}
	if code != wantRouted {
		t.Fatalf("expected run doctor exit %d for %d failed checks, got %d", wantRouted, routed.Failed, code)
	}
	if !strings.Contains(out.String(), `"summary"`) {
		t.Fatalf("expected json report from top-level doctor")
	}

	// Retired top-level service spelling must fail as a usage error; quota service cat succeeds.
	out.Reset()
	diag.Reset()
	code = run([]string{"service", "cat"}, out, diag, provider.Reader{})
	if code != 1 {
		t.Fatalf("expected retired top-level service to exit 1, got %d", code)
	}
	out.Reset()
	diag.Reset()
	code = run([]string{"quota", "service", "cat"}, out, diag, provider.Reader{})
	if code != 0 {
		t.Fatalf("expected run quota service cat exit 0, got %d", code)
	}
	if !strings.Contains(out.String(), "tokenbadger.service") {
		t.Fatalf("expected unit content from quota service cat: %s", out.String())
	}
}

// TestDoctorProberResolvesRegistryOverride proves the doctor-path prober
// construction (quota.NewDefaultProber with the registry's WindowMinutes
// resolver, as used by checkCodexProber/checkMetamuseProber) honors a registry
// window override: with openai-codex overridden from the built-in 300 to
// 10080, the Weekly window becomes the headline, while the nil-resolver
// (built-in) construction keeps the Session headline.
func TestDoctorProberResolvesRegistryOverride(t *testing.T) {
	codexBody := `{
		"plan_type": "pro",
		"rate_limit": {
			"primary_window": {"used_percent": 2, "limit_window_seconds": 18000, "reset_at": "2026-10-25T18:00:00Z"},
			"secondary_window": {"used_percent": 4, "limit_window_seconds": 604800, "reset_at": "2026-10-26T00:00:00Z"}
		}
	}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(codexBody))
	}))
	defer srv.Close()
	t.Setenv("OPENAI_CODEX_USAGE_URL", srv.URL)
	t.Setenv("OPENAI_CODEX_ACCESS_TOKEN", "test-codex-tok")

	cfgPath := filepath.Join(t.TempDir(), "quota_config.json")
	cfg := `{"plans":{"openai-codex":{"enabled":true,"window_minutes":10080}}}`
	if err := os.WriteFile(cfgPath, []byte(cfg), 0600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	reg, err := quota.NewRegistry(cfgPath)
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	if got := reg.WindowMinutes("openai-codex"); got != 10080 {
		t.Fatalf("registry openai-codex window = %d, want 10080 (override)", got)
	}

	plan := &quota.Plan{ID: "openai-codex", Vendor: "openai"}
	ctx := context.Background()

	// Doctor-path construction with the registry resolver.
	snap, err := quota.NewDefaultProber(reg.WindowMinutes).Probe(ctx, plan)
	if err != nil {
		t.Fatalf("registry-resolver probe: %v", err)
	}
	if snap.UsedPercent != 4 || snap.WindowMinutes != 10080 {
		t.Errorf("registry headline = %v%%/%dm, want 4%%/10080m (Weekly override)",
			snap.UsedPercent, snap.WindowMinutes)
	}

	// Control: built-in-only construction keeps the Session headline.
	snap, err = quota.NewDefaultProber(nil).Probe(ctx, plan)
	if err != nil {
		t.Fatalf("built-in probe: %v", err)
	}
	if snap.UsedPercent != 2 || snap.WindowMinutes != 300 {
		t.Errorf("built-in headline = %v%%/%dm, want 2%%/300m (Session)",
			snap.UsedPercent, snap.WindowMinutes)
	}
}

// TestDoctorCheckCodexProberUsesRegistryWindowOverride exercises the actual
// doctor entry point (checkCodexProber -> doctorWindowResolver ->
// quota.NewDefaultProber), not just the prober constructor replicated by
// TestDoctorProberResolvesRegistryOverride above. That earlier test passes
// reg.WindowMinutes / nil explicitly, so it would still pass if doctor.go
// stopped wiring the registry resolver into its checks; this test would not.
//
// Built-in DefaultPlans window for openai-codex: 300 minutes (Session, 2%).
// Registry override used here: 10080 minutes (Weekly, 4%). The fixture's two
// windows therefore select different headlines under the two values, and the
// doctor check surfaces the headline as the quota percentage in its Details.
// The no-override half is included as a contrast pair through the same doctor
// entry point: an empty config dir must fall back to the built-in headline.
func TestDoctorCheckCodexProberUsesRegistryWindowOverride(t *testing.T) {
	const builtinMinutes = 300    // DefaultPlans()["openai-codex"].WindowMinutes
	const registryMinutes = 10080 // registry override below; deliberately != built-in
	if got := quota.DefaultPlans()["openai-codex"].WindowMinutes; got != builtinMinutes {
		t.Fatalf("built-in openai-codex window = %d, want %d", got, builtinMinutes)
	}

	codexBody := `{
		"plan_type": "pro",
		"rate_limit": {
			"primary_window": {"used_percent": 2, "limit_window_seconds": 18000, "reset_at": "2026-10-25T18:00:00Z"},
			"secondary_window": {"used_percent": 4, "limit_window_seconds": 604800, "reset_at": "2026-10-26T00:00:00Z"}
		}
	}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(codexBody))
	}))
	defer srv.Close()
	t.Setenv("OPENAI_CODEX_USAGE_URL", srv.URL)
	t.Setenv("OPENAI_CODEX_ACCESS_TOKEN", "test-codex-tok")

	// Registry override at the path doctorWindowResolver loads via
	// quota.NewRegistry("") (DefaultConfigPath under TOKENBADGER_DB_DIR).
	overrideDir := t.TempDir()
	cfg := `{"plans":{"openai-codex":{"enabled":true,"window_minutes":10080}}}`
	if err := os.WriteFile(filepath.Join(overrideDir, "quota_config.json"), []byte(cfg), 0600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	t.Setenv("TOKENBADGER_DB_DIR", overrideDir)
	if resolver := doctorWindowResolver(); resolver == nil || resolver("openai-codex") != registryMinutes {
		t.Fatalf("doctorWindowResolver with override = %v, want resolver returning %d", resolver, registryMinutes)
	}
	result := checkCodexProber()
	if result.Name != "OpenAI Codex Prober" {
		t.Fatalf("doctor check name = %q, want OpenAI Codex Prober", result.Name)
	}
	if !strings.Contains(result.Details, "quota: 4.0%") {
		t.Errorf("doctor headline with registry window %dm = %q, want quota: 4.0%% (Weekly)", registryMinutes, result.Details)
	}

	// Contrast: same doctor entry point with no override falls back to the
	// built-in 300m Session headline (2%).
	t.Setenv("TOKENBADGER_DB_DIR", t.TempDir())
	if resolver := doctorWindowResolver(); resolver == nil || resolver("openai-codex") != builtinMinutes {
		t.Fatalf("doctorWindowResolver without override = %v, want resolver returning %d", resolver, builtinMinutes)
	}
	result = checkCodexProber()
	if !strings.Contains(result.Details, "quota: 2.0%") {
		t.Errorf("doctor headline with built-in window %dm = %q, want quota: 2.0%% (Session)", builtinMinutes, result.Details)
	}
}

// TestDoctorCheckMetamuseProberUsesRegistryWindowOverride is the Metamuse
// counterpart of TestDoctorCheckCodexProberUsesRegistryWindowOverride. It
// exercises the actual doctor entry point (checkMetamuseProber ->
// doctorWindowResolver -> quota.NewDefaultProber), which the Codex test
// cannot cover: the resolver is plan-keyed and the prober matches a
// different ai-usagebar entry (id "metamuse", canonicalized to
// metamuse-coder), so wiring or matching regressions specific to
// metamuse-coder would pass the Codex test while breaking this one. The
// no-override contrast is repeated through this entry point for the same
// reason: the Codex contrast only proves the shared resolver's fallback
// when queried for openai-codex, not for metamuse-coder.
//
// Built-in DefaultPlans window for metamuse-coder: 300 minutes (Session,
// 11%) — the same 300 as openai-codex, verified below against DefaultPlans.
// Registry override used here: 10080 minutes (Weekly, 23%). The fixture's
// two windows therefore select different headlines under the two values,
// and the doctor check surfaces the headline as the quota percentage in
// its Details.
func TestDoctorCheckMetamuseProberUsesRegistryWindowOverride(t *testing.T) {
	const builtinMinutes = 300    // DefaultPlans()["metamuse-coder"].WindowMinutes
	const registryMinutes = 10080 // registry override below; deliberately != built-in
	if got := quota.DefaultPlans()["metamuse-coder"].WindowMinutes; got != builtinMinutes {
		t.Fatalf("built-in metamuse-coder window = %d, want %d", got, builtinMinutes)
	}

	metaBody := `{
		"plan": "mimo-coder",
		"windows": [
			{"label": "Session", "used_percent": 11, "window_minutes": 300, "resets_at": "2026-10-25T18:00:00Z"},
			{"label": "Weekly", "used_percent": 23, "window_minutes": 10080, "resets_at": "2026-10-26T00:00:00Z"}
		]
	}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(metaBody))
	}))
	defer srv.Close()
	t.Setenv("METAMUSE_API_URL", srv.URL)
	t.Setenv("METAMUSE_API_KEY", "test-meta-tok")

	// Registry override at the path doctorWindowResolver loads via
	// quota.NewRegistry("") (DefaultConfigPath under TOKENBADGER_DB_DIR).
	overrideDir := t.TempDir()
	cfg := `{"plans":{"metamuse-coder":{"enabled":true,"window_minutes":10080}}}`
	if err := os.WriteFile(filepath.Join(overrideDir, "quota_config.json"), []byte(cfg), 0600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	t.Setenv("TOKENBADGER_DB_DIR", overrideDir)
	if resolver := doctorWindowResolver(); resolver == nil || resolver("metamuse-coder") != registryMinutes {
		t.Fatalf("doctorWindowResolver with override = %v, want resolver returning %d", resolver, registryMinutes)
	}
	result := checkMetamuseProber(t.TempDir())
	if result.Name != "Meta Muse Coder Prober" {
		t.Fatalf("doctor check name = %q, want Meta Muse Coder Prober", result.Name)
	}
	if !strings.Contains(result.Details, "quota: 23.0%") {
		t.Errorf("doctor headline with registry window %dm = %q, want quota: 23.0%% (Weekly)", registryMinutes, result.Details)
	}

	// Contrast: same doctor entry point with no override falls back to the
	// built-in 300m Session headline (11%).
	t.Setenv("TOKENBADGER_DB_DIR", t.TempDir())
	if resolver := doctorWindowResolver(); resolver == nil || resolver("metamuse-coder") != builtinMinutes {
		t.Fatalf("doctorWindowResolver without override = %v, want resolver returning %d", resolver, builtinMinutes)
	}
	result = checkMetamuseProber(t.TempDir())
	if !strings.Contains(result.Details, "quota: 11.0%") {
		t.Errorf("doctor headline with built-in window %dm = %q, want quota: 11.0%% (Session)", builtinMinutes, result.Details)
	}
}

func writeDoctorTelemetryRow(t *testing.T, path, ts string) {
	t.Helper()
	row := `{"plan":"openai-codex","timestamp":"` + ts + `","used_percent":40.0,"source":"test"}` + "\n"
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		t.Fatalf("open telemetry: %v", err)
	}
	defer f.Close()
	if _, err := f.WriteString(row); err != nil {
		t.Fatalf("write telemetry: %v", err)
	}
}

// A telemetry log with an 8h outage must downgrade the readiness check to
// WARN instead of reporting a healthy log; a tight log stays PASS.
func TestDoctorTelemetryLogSurfacesGaps(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "quota_telemetry.jsonl")
	writeDoctorTelemetryRow(t, path, "2026-10-10T00:00:00Z")
	writeDoctorTelemetryRow(t, path, "2026-10-10T00:00:30Z")

	if got := checkTelemetryLogs(dir); got.RawCode != StatusPass {
		t.Fatalf("tight log check = %v (%s), want PASS", got.RawCode, got.Details)
	}

	writeDoctorTelemetryRow(t, path, "2026-10-10T08:00:00Z")
	got := checkTelemetryLogs(dir)
	if got.RawCode != StatusWarn {
		t.Fatalf("gapped log check = %v (%s), want WARN", got.RawCode, got.Details)
	}
	if !strings.Contains(got.Details, "telemetry gap") {
		t.Fatalf("WARN details must name the telemetry gap: %q", got.Details)
	}
	if got.Remedy == "" {
		t.Fatalf("WARN must carry a remedy")
	}
}

// A live probe that returned the no-reading sentinel must not be reported as a
// measured 0.0% quota; a genuine 0% keeps its number.
func TestDoctorQuotaTextRendersNoReadingSentinel(t *testing.T) {
	sentinel := &quota.QuotaSnapshot{Plan: "openai-codex", Timestamp: time.Now().UTC(), UsedPercent: 0, Source: "ai-usagebar", RawText: "\u26a0"}
	if got := doctorQuotaText(sentinel); got != "no reading ⚠" {
		t.Errorf("sentinel quota text = %q, want the no-reading marker", got)
	}
	reported := &quota.QuotaSnapshot{Plan: "antigravity", Timestamp: time.Now().UTC(), UsedPercent: 0, WindowMinutes: 300, Source: "ai-usagebar"}
	if got := doctorQuotaText(reported); got != "0.0%" {
		t.Errorf("reported 0%% quota text = %q, want 0.0%%", got)
	}
	// A non-glyph row with no window identity is a no-reading on ingest, so
	// doctor must not present its bare percent as a measurement either.
	identityless := &quota.QuotaSnapshot{Plan: "deepseek", Timestamp: time.Now().UTC(), UsedPercent: 40, Source: "ai-usagebar"}
	if got := doctorQuotaText(identityless); got != "no reading ⚠" {
		t.Errorf("identity-less quota text = %q, want the no-reading marker", got)
	}
}

func TestDoctorCheckHostCredentialsProvenance(t *testing.T) {
	t.Run("env_yolo_grants_without_file_fallback", func(t *testing.T) {
		tmpHome := t.TempDir()
		t.Setenv("HOME", tmpHome)
		t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(tmpHome, ".claude"))
		t.Setenv("OPENROUTER_API_KEY", "or-env-test")
		t.Setenv("OPENROUTER_MANAGEMENT_KEY", "")
		t.Setenv("METAMUSE_API_KEY", "mm-env-test")
		t.Setenv("METAMUSE_TOKEN", "")

		res := checkHostCredentials()
		if res.RawCode != StatusPass {
			t.Fatalf("expected StatusPass, got %v (details: %s)", res.RawCode, res.Details)
		}
		if !strings.Contains(res.Details, "OpenRouter: env/yolo grant (env:OPENROUTER_API_KEY)") {
			t.Errorf("expected OpenRouter env/yolo grant provenance, got: %s", res.Details)
		}
		if !strings.Contains(res.Details, "Meta Muse: env/yolo grant (env:METAMUSE_API_KEY)") {
			t.Errorf("expected Meta Muse env/yolo grant provenance, got: %s", res.Details)
		}
		if !strings.Contains(res.Details, "Claude: no file-scraped .credentials.json fallback") {
			t.Errorf("expected Claude no-fallback note, got: %s", res.Details)
		}
	})

	t.Run("claude_file_scraped_fallback_warns", func(t *testing.T) {
		tmpHome := t.TempDir()
		claudeDir := filepath.Join(tmpHome, ".claude")
		if err := os.MkdirAll(claudeDir, 0700); err != nil {
			t.Fatalf("mkdir claudeDir: %v", err)
		}
		credPath := filepath.Join(claudeDir, ".credentials.json")
		if err := os.WriteFile(credPath, []byte(`{"claudeAiOauth":{"accessToken":"synthetic"}}`), 0600); err != nil {
			t.Fatalf("write .credentials.json: %v", err)
		}

		t.Setenv("HOME", tmpHome)
		t.Setenv("CLAUDE_CONFIG_DIR", claudeDir)
		t.Setenv("OPENROUTER_API_KEY", "or-env-test")
		t.Setenv("OPENROUTER_MANAGEMENT_KEY", "")
		t.Setenv("METAMUSE_API_KEY", "")
		t.Setenv("METAMUSE_TOKEN", "mm-token-test")

		res := checkHostCredentials()
		if res.RawCode != StatusWarn {
			t.Fatalf("expected StatusWarn when Claude file-scraped fallback is present, got %v (details: %s)", res.RawCode, res.Details)
		}
		if !strings.Contains(res.Details, "WARNING file-scraped fallback") || !strings.Contains(res.Details, credPath) {
			t.Errorf("expected Claude file-scraped warning with path %s, got: %s", credPath, res.Details)
		}
		if !strings.Contains(res.Details, "Meta Muse: env/yolo grant (env:METAMUSE_TOKEN)") {
			t.Errorf("expected Meta Muse env/yolo grant provenance, got: %s", res.Details)
		}
		if !strings.Contains(res.Remedy, "yolo-jail") {
			t.Errorf("expected remedy mentioning yolo-jail broker tokens, got: %s", res.Remedy)
		}
	})

	t.Run("none_configured_warns", func(t *testing.T) {
		tmpHome := t.TempDir()
		t.Setenv("HOME", tmpHome)
		t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(tmpHome, ".claude"))
		t.Setenv("OPENROUTER_API_KEY", "")
		t.Setenv("OPENROUTER_MANAGEMENT_KEY", "")
		t.Setenv("METAMUSE_API_KEY", "")
		t.Setenv("METAMUSE_TOKEN", "")

		res := checkHostCredentials()
		if res.RawCode != StatusWarn {
			t.Fatalf("expected StatusWarn when no credentials configured, got %v", res.RawCode)
		}
		if !strings.Contains(res.Details, "OpenRouter: not configured") || !strings.Contains(res.Details, "Meta Muse: not configured") {
			t.Errorf("expected not-configured details, got: %s", res.Details)
		}
	})
}

func TestDoctorSurfacesCorruptStateMissingConfigAndGapWriteErrors(t *testing.T) {
	dir := t.TempDir()

	// Missing quota_config.json -> Plan Registry fails visibly.
	if res := checkPlanRegistry(dir); res.RawCode != StatusFail || !strings.Contains(res.Details, "quota_config.json") {
		t.Fatalf("expected StatusFail naming quota_config.json when missing, got %+v", res)
	}

	// Corrupt quota_config.json -> Plan Registry fails visibly.
	if err := os.WriteFile(filepath.Join(dir, "quota_config.json"), []byte("{bad"), 0644); err != nil {
		t.Fatal(err)
	}
	if res := checkPlanRegistry(dir); res.RawCode != StatusFail || !strings.Contains(res.Details, "quota_config.json") {
		t.Fatalf("expected StatusFail naming quota_config.json when corrupt, got %+v", res)
	}

	// Corrupt quota_state.json -> Quota State fails visibly.
	if err := os.WriteFile(filepath.Join(dir, "quota_state.json"), []byte("{bad"), 0644); err != nil {
		t.Fatal(err)
	}
	if res := checkQuotaState(dir); res.RawCode != StatusFail || !strings.Contains(res.Details, "quota_state.json") {
		t.Fatalf("expected StatusFail naming quota_state.json when corrupt, got %+v", res)
	}

	// Gap write error in latest tick_summary -> Quota Gaps fails visibly.
	summaryLine := `{"timestamp":"2026-10-16T12:00:00Z","kind":"tick_summary","success":false,"gap_write_errors":["openai-codex: permission denied"]}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "quota_probe_debug.jsonl"), []byte(summaryLine), 0644); err != nil {
		t.Fatal(err)
	}
	if res := checkQuotaGaps(dir); res.RawCode != StatusFail || !strings.Contains(res.Details, "gap_write_errors") {
		t.Fatalf("expected StatusFail surfacing gap_write_errors, got %+v", res)
	}
}

func TestDoctorNativeCredentialProvenanceAllSixVendors(t *testing.T) {
	t.Run("all_env_provenance_passes", func(t *testing.T) {
		tmp := t.TempDir()
		agyBin := filepath.Join(tmp, "bin")
		if err := os.MkdirAll(agyBin, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(agyBin, "agy"), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", agyBin+string(os.PathListSeparator)+os.Getenv("PATH"))
		t.Setenv("ANTHROPIC_OAUTH_TOKEN", "ant-env")
		t.Setenv("OPENROUTER_API_KEY", "or-env")
		t.Setenv("DEEPSEEK_API_KEY", "ds-env")
		t.Setenv("METAMUSE_API_KEY", "mm-env")
		t.Setenv("OPENAI_CODEX_ACCESS_TOKEN", "oai-env")

		res := checkNativeCredentialProvenance()
		if res.RawCode != StatusPass {
			t.Fatalf("expected StatusPass when all env credentials present, got %s (%s)", res.Status, res.Details)
		}
		for _, vendor := range []string{"anthropic-claude", "openrouter", "deepseek", "metamuse-coder", "antigravity", "openai-codex"} {
			if !strings.Contains(res.Details, vendor) {
				t.Errorf("details missing vendor %q: %s", vendor, res.Details)
			}
		}
	})

	t.Run("claude_credentials_file_fallback_warns", func(t *testing.T) {
		tmpHome := t.TempDir()
		claudeDir := filepath.Join(tmpHome, ".claude")
		if err := os.MkdirAll(claudeDir, 0700); err != nil {
			t.Fatal(err)
		}
		creds := fmt.Sprintf(`{"claudeAiOauth":{"accessToken":"sk-ant-oat-test","expiresAt":%d}}`, time.Now().Add(time.Hour).UnixMilli())
		if err := os.WriteFile(filepath.Join(claudeDir, ".credentials.json"), []byte(creds), 0600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("HOME", tmpHome)
		t.Setenv("CLAUDE_CONFIG_DIR", claudeDir)
		t.Setenv("ANTHROPIC_OAUTH_TOKEN", "")
		t.Setenv("CLAUDE_OAUTH_TOKEN", "")
		t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "")

		res := checkNativeCredentialProvenance()
		if res.RawCode != StatusWarn {
			t.Fatalf("expected StatusWarn when Claude .credentials.json fallback is used, got %s (%s)", res.Status, res.Details)
		}
		if !strings.Contains(res.Details, ".credentials.json") {
			t.Errorf("details must explicitly flag .credentials.json fallback: %s", res.Details)
		}
	})
}

func TestSummarizeDoctorChecks(t *testing.T) {
	t.Run("no_failures", func(t *testing.T) {
		results := []DoctorCheckResult{
			{Name: "Runtime Environment", RawCode: StatusPass},
			{Name: "Go Toolchain", RawCode: StatusWarn},
		}
		passed, warned, failed, summary := summarizeDoctorChecks(results)
		if passed != 1 || warned != 1 || failed != 0 {
			t.Fatalf("counts = (%d, %d, %d), want (1, 1, 0)", passed, warned, failed)
		}
		if summary != "1 passed, 1 warnings, 0 failed" {
			t.Fatalf("summary = %q, want %q", summary, "1 passed, 1 warnings, 0 failed")
		}
	})

	t.Run("single_failure", func(t *testing.T) {
		results := []DoctorCheckResult{
			{Name: "Runtime Environment", RawCode: StatusPass},
			{Name: "Plan Registry", RawCode: StatusFail},
		}
		passed, warned, failed, summary := summarizeDoctorChecks(results)
		if passed != 1 || warned != 0 || failed != 1 {
			t.Fatalf("counts = (%d, %d, %d), want (1, 0, 1)", passed, warned, failed)
		}
		want := "1 passed, 0 warnings, 1 failed (Plan Registry)"
		if summary != want {
			t.Fatalf("summary = %q, want %q", summary, want)
		}
	})

	t.Run("multiple_failures", func(t *testing.T) {
		results := []DoctorCheckResult{
			{Name: "Runtime Environment", RawCode: StatusPass},
			{Name: "Plan Registry", RawCode: StatusFail},
			{Name: "Go Build Cache", RawCode: StatusWarn},
			{Name: "Edge Continuity Audit", RawCode: StatusFail},
		}
		passed, warned, failed, summary := summarizeDoctorChecks(results)
		if passed != 1 || warned != 1 || failed != 2 {
			t.Fatalf("counts = (%d, %d, %d), want (1, 1, 2)", passed, warned, failed)
		}
		want := "1 passed, 1 warnings, 2 failed (Plan Registry, Edge Continuity Audit)"
		if summary != want {
			t.Fatalf("summary = %q, want %q", summary, want)
		}
	})
}

func TestDoctorSummarySurfacesFailedCheckNames(t *testing.T) {
	dir := t.TempDir()
	writeContinuityEdges(t, dir, "muse-code", 0, 90, 13*time.Hour, false)

	// Text mode: Result line must include the failed check name.
	out := &bytes.Buffer{}
	diag := &bytes.Buffer{}
	code := runDoctor([]string{"quota-continuity", "--durable-dir", dir}, out, diag)
	if code != 1 {
		t.Fatalf("expected exit 1, got %d (out: %s)", code, out.String())
	}
	var resultLine string
	for _, line := range strings.Split(out.String(), "\n") {
		if strings.HasPrefix(line, "Result:") {
			resultLine = line
			break
		}
	}
	if resultLine == "" {
		t.Fatalf("missing Result: summary line in output:\n%s", out.String())
	}
	if !strings.Contains(resultLine, "1 failed (Edge Continuity Audit)") {
		t.Fatalf("Result line = %q, want failed check name surfaced", resultLine)
	}

	// JSON mode: Summary field must include the failed check name.
	out.Reset()
	diag.Reset()
	code = runDoctor([]string{"quota-continuity", "--json", "--durable-dir", dir}, out, diag)
	if code != 1 {
		t.Fatalf("expected exit 1 in json mode, got %d", code)
	}
	var rep QuotaContinuityReport
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal json: %v", err)
	}
	if !strings.Contains(rep.Summary, "1 failed (Edge Continuity Audit)") {
		t.Fatalf("JSON summary = %q, want failed check name surfaced", rep.Summary)
	}

	// Full doctor command: isolate HOME/XDG so Plan Registry fails, and verify
	// every failed check name appears on the Result: summary line.
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmpHome, ".config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(tmpHome, ".local", "share"))
	t.Setenv("TOKENBADGER_DURABLE_DIR", filepath.Join(tmpHome, "durable"))

	out.Reset()
	diag.Reset()
	code = runDoctor([]string{"--json"}, out, diag)
	if code != 1 {
		t.Fatalf("expected exit 1 from full doctor with missing config, got %d", code)
	}
	var fullRep DoctorReport
	if err := json.Unmarshal(out.Bytes(), &fullRep); err != nil {
		t.Fatalf("unmarshal full doctor json: %v", err)
	}
	if fullRep.Failed == 0 {
		t.Fatalf("expected at least 1 failed check in isolated env")
	}
	for _, c := range fullRep.Checks {
		if c.RawCode == StatusFail || c.Status == StatusFail.String() {
			if !strings.Contains(fullRep.Summary, c.Name) {
				t.Errorf("JSON summary %q missing failed check %q", fullRep.Summary, c.Name)
			}
		}
	}

	out.Reset()
	diag.Reset()
	code = runDoctor([]string{}, out, diag)
	if code != 1 {
		t.Fatalf("expected exit 1 from full doctor text mode, got %d", code)
	}
	var fullResultLine string
	for _, line := range strings.Split(out.String(), "\n") {
		if strings.HasPrefix(line, "Result:") {
			fullResultLine = line
			break
		}
	}
	if fullResultLine == "" {
		t.Fatalf("missing Result: summary line in full doctor output:\n%s", out.String())
	}
	if !strings.Contains(fullResultLine, "Plan Registry") {
		t.Fatalf("full doctor Result line = %q, want Plan Registry surfaced", fullResultLine)
	}
}

func TestCheckDurableStorageFixFailureReturnsFail(t *testing.T) {
	tmp := t.TempDir()
	blocker := filepath.Join(tmp, "notadir")
	if err := os.WriteFile(blocker, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	res := checkDurableStorage(filepath.Join(blocker, "durable"), "test", true)
	if res.RawCode != StatusFail || res.Status != StatusFail.String() {
		t.Fatalf("checkDurableStorage with unwritable parent = %+v, want StatusFail", res)
	}
}
