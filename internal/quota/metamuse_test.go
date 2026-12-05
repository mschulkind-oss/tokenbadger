package quota

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestMetaAuthResolver(t *testing.T) {
	tmpDir := t.TempDir()

	// 1. Resolve from METAMUSE_API_KEY
	r1 := &MetaAuthResolver{
		EnvLookup: func(k string) string {
			if k == "METAMUSE_API_KEY" {
				return "test-api-key-1"
			}
			return ""
		},
		HomeDir:    func() (string, error) { return tmpDir, nil },
		DurableDir: tmpDir,
	}
	auth1, err := r1.Resolve()
	if err != nil || auth1.Token != "test-api-key-1" || auth1.Source != "env:METAMUSE_API_KEY" {
		t.Fatalf("failed resolving from METAMUSE_API_KEY: %+v, err: %v", auth1, err)
	}

	// 2. Resolve from METAMUSE_TOKEN
	r2 := &MetaAuthResolver{
		EnvLookup: func(k string) string {
			if k == "METAMUSE_TOKEN" {
				return "test-bearer-token-2"
			}
			return ""
		},
		HomeDir:    func() (string, error) { return tmpDir, nil },
		DurableDir: tmpDir,
	}
	auth2, err := r2.Resolve()
	if err != nil || auth2.Token != "test-bearer-token-2" || auth2.Source != "env:METAMUSE_TOKEN" {
		t.Fatalf("failed resolving from METAMUSE_TOKEN: %+v, err: %v", auth2, err)
	}

	// 3. Resolve from quota file credentials
	quotaFile := filepath.Join(tmpDir, "metamuse_quota.json")
	if err := os.WriteFile(quotaFile, []byte(`{"api_key": "file-secret-key"}`), 0644); err != nil {
		t.Fatalf("failed to write test quota file: %v", err)
	}
	r3 := &MetaAuthResolver{
		EnvLookup:  func(string) string { return "" },
		HomeDir:    func() (string, error) { return tmpDir, nil },
		DurableDir: tmpDir,
	}
	auth3, err := r3.Resolve()
	if err != nil || auth3.Token != "file-secret-key" {
		t.Fatalf("failed resolving from quota file: %+v, err: %v", auth3, err)
	}
	_ = os.Remove(quotaFile)

	// 4. Resolve from Pi auth.json
	piDir := filepath.Join(tmpDir, ".pi", "agent")
	if err := os.MkdirAll(piDir, 0755); err != nil {
		t.Fatalf("failed to make pi dir: %v", err)
	}
	authJSON := filepath.Join(piDir, "auth.json")
	authContent := `{
		"metamuse": {
			"apiKey": "pi-auth-secret-123"
		}
	}`
	if err := os.WriteFile(authJSON, []byte(authContent), 0644); err != nil {
		t.Fatalf("failed to write pi auth.json: %v", err)
	}

	r4 := &MetaAuthResolver{
		EnvLookup:  func(string) string { return "" },
		HomeDir:    func() (string, error) { return tmpDir, nil },
		DurableDir: tmpDir,
	}
	auth4, err := r4.Resolve()
	if err != nil || auth4.Token != "pi-auth-secret-123" {
		t.Fatalf("failed resolving from Pi auth.json: %+v, err: %v", auth4, err)
	}

	// 5. Plain string in Pi auth.json
	authContentString := `{
		"meta-muse": "plain-pi-secret-456"
	}`
	if err := os.WriteFile(authJSON, []byte(authContentString), 0644); err != nil {
		t.Fatalf("failed to write pi auth.json string: %v", err)
	}
	auth5, err := r4.Resolve()
	if err != nil || auth5.Token != "plain-pi-secret-456" {
		t.Fatalf("failed resolving string from Pi auth.json: %+v, err: %v", auth5, err)
	}

	// 6. No credentials, but quota file exists (telemetry only)
	_ = os.Remove(authJSON)
	if err := os.WriteFile(quotaFile, []byte(`{"used_percent": 45.0}`), 0644); err != nil {
		t.Fatalf("failed to write telemetry file: %v", err)
	}
	auth6, err := r4.Resolve()
	if err != nil || auth6.QuotaFile != quotaFile {
		t.Fatalf("expected telemetry file resolution, got %+v, err: %v", auth6, err)
	}
	_ = os.Remove(quotaFile)

	// 7. Nothing configured -> ErrNoMetaAuth
	_, err = r4.Resolve()
	if err != ErrNoMetaAuth {
		t.Fatalf("expected ErrNoMetaAuth, got %v", err)
	}
}

func TestMetamuseEdgeTransitionDetection(t *testing.T) {
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "config.json")
	reg, _ := NewRegistry(cfgPath)

	t0 := time.Now().UTC().Add(-10 * time.Minute)
	t1 := t0.Add(2 * time.Minute)
	t2 := t1.Add(2 * time.Minute)

	mockProber := &MockProber{
		Snapshots: map[string]*QuotaSnapshot{
			"metamuse-coder": {
				Plan:          "metamuse-coder",
				Timestamp:     t0,
				UsedPercent:   40.0,
				WindowMinutes: 300,
				PlanType:      "mimo-coder",
			},
		},
	}

	reg.SetDurableDir(tmpDir)
	tracker, err := NewTracker(reg, mockProber, nil)
	if err != nil {
		t.Fatalf("failed to create tracker: %v", err)
	}
	if err := tracker.SetDurableDir(tmpDir); err != nil {
		t.Fatalf("failed to set durable dir: %v", err)
	}

	// 1. Initial tick (seeds last state, no edge)
	edges1, err := tracker.Tick(context.Background())
	if err != nil {
		t.Fatalf("tick 1 failed: %v", err)
	}
	if len(edges1) != 0 {
		t.Fatalf("expected 0 edges on seed tick, got %d", len(edges1))
	}

	// 2. Second tick: Metamuse percentage increases 40.0% -> 41.0%
	mockProber.Snapshots["metamuse-coder"] = &QuotaSnapshot{
		Plan:          "metamuse-coder",
		Timestamp:     t1,
		UsedPercent:   41.0,
		WindowMinutes: 300,
		PlanType:      "mimo-coder",
	}

	edges2, err := tracker.Tick(context.Background())
	if err != nil {
		t.Fatalf("tick 2 failed: %v", err)
	}
	if len(edges2) != 1 {
		t.Fatalf("expected 1 edge detected, got %d", len(edges2))
	}

	e := edges2[0]
	if e.Plan != "metamuse-coder" {
		t.Fatalf("expected plan metamuse-coder, got %s", e.Plan)
	}
	if e.FromPercent != 40.0 || e.ToPercent != 41.0 || e.DeltaPercent != 1.0 {
		t.Fatalf("unexpected edge values: %+v", e)
	}
	if e.IsReset {
		t.Fatalf("expected regular edge, got reset")
	}

	// 3. Third tick: Metamuse resets 41.0% -> 0.0%
	mockProber.Snapshots["metamuse-coder"] = &QuotaSnapshot{
		Plan:          "metamuse-coder",
		Timestamp:     t2,
		UsedPercent:   0.0,
		WindowMinutes: 300,
		PlanType:      "mimo-coder",
	}

	edges3, err := tracker.Tick(context.Background())
	if err != nil {
		t.Fatalf("tick 3 failed: %v", err)
	}
	if len(edges3) != 1 {
		t.Fatalf("expected 1 reset edge detected, got %d", len(edges3))
	}
	if !edges3[0].IsReset {
		t.Fatalf("expected reset edge to have IsReset=true")
	}
	if edges3[0].Plan != "metamuse-coder" {
		t.Fatalf("expected plan metamuse-coder on reset edge, got %s", edges3[0].Plan)
	}

	// 4. Read back logged edges
	loggedEdges, err := tracker.ReadEdges(0, "metamuse-coder")
	if err != nil {
		t.Fatalf("failed reading logged edges: %v", err)
	}
	if len(loggedEdges) != 2 {
		t.Fatalf("expected 2 logged edges for metamuse-coder, got %d", len(loggedEdges))
	}
}

func TestMetaAuthResolverWithTokenbadgerEnv(t *testing.T) {
	tmpHome := t.TempDir()
	cfgDir := filepath.Join(tmpHome, ".config", "tokenbadger")
	if err := os.MkdirAll(cfgDir, 0700); err != nil {
		t.Fatalf("failed to create cfgDir: %v", err)
	}
	envPath := filepath.Join(cfgDir, "env")
	envContent := `export METAMUSE_API_KEY="sk-meta-tokenbadger-token"`
	if err := os.WriteFile(envPath, []byte(envContent), 0600); err != nil {
		t.Fatalf("failed to write env: %v", err)
	}

	resolver := &MetaAuthResolver{
		EnvLookup: func(k string) string { return "" },
		HomeDir:   func() (string, error) { return tmpHome, nil },
	}

	auth, err := resolver.Resolve()
	if err != nil {
		t.Fatalf("expected Resolve to succeed, got %v", err)
	}
	if auth == nil || auth.Token != "sk-meta-tokenbadger-token" {
		t.Fatalf("expected token sk-meta-tokenbadger-token from env, got %+v", auth)
	}
}
