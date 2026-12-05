package quota

import (
	"path/filepath"
	"testing"
	"time"
)

func TestClassifyModelType(t *testing.T) {
	cases := []struct {
		model    string
		expected string
	}{
		{"gpt-6.1-sol", "gpt-6"},
		{"gpt-6-astra", "gpt-6"},
		{"openai-codex", "gpt-6"},
		{"deepseek/deepseek-v4.1-flash:floor", "deepseek"},
		{"deepseek-chat", "deepseek"},
		{"metamuse/mimo-coder", "muse"},
		{"meta-muse/muse", "muse"},
		{"claude-3-7-sonnet", "claude"},
		{"claude-3-5-haiku", "claude"},
		{"gemini-2.5-pro", "gemini"},
		{"qwen/qwen3.8-27b", "qwen"},
		{"random-custom-model", "other"},
	}

	for _, c := range cases {
		got := ClassifyModelType(c.model)
		if got != c.expected {
			t.Errorf("model %q: got %q, want %q", c.model, got, c.expected)
		}
	}
}

func TestSessionCacheTimeBreakdownHourlyAndDaily(t *testing.T) {
	tmpDir := t.TempDir()
	cachePath := filepath.Join(tmpDir, "test_cache.json")

	sc, err := NewSessionCache(cachePath)
	if err != nil {
		t.Fatalf("failed to create session cache: %v", err)
	}

	now := time.Date(2026, 10, 13, 14, 30, 0, 0, time.UTC)
	oneHourAgo := now.Add(-1 * time.Hour)
	yesterday := now.Add(-24 * time.Hour)

	// Add synthetic turns
	sc.BackfillTurn("sess-1", &CachedTurn{
		ID:        "turn-1",
		Timestamp: now,
		Repo:      "projects/tokenbadger",
		Role:      "coordinator",
		Provider:  "openai-codex",
		Model:     "gpt-6.1-sol",
		Input:     1000,
		Output:    200,
		CacheRead: 5000,
		Cost:      0.05,
	})

	sc.BackfillTurn("sess-1", &CachedTurn{
		ID:        "turn-2",
		Timestamp: oneHourAgo,
		Repo:      "projects/tokenbadger",
		Role:      "worker",
		Provider:  "openrouter",
		Model:     "deepseek/deepseek-v4.1-flash:floor",
		Input:     2000,
		Output:    500,
		CacheRead: 8000,
		Cost:      0.01,
	})

	sc.BackfillTurn("sess-2", &CachedTurn{
		ID:        "turn-3",
		Timestamp: yesterday,
		Repo:      "dotfiles",
		Role:      "coordinator",
		Provider:  "metamuse",
		Model:     "metamuse/mimo-coder",
		Input:     3000,
		Output:    400,
		CacheRead: 6000,
		Cost:      0.02,
	})

	// 1. Hourly breakdown
	respHourly := sc.TimeBreakdown(TimeBreakdownFilter{
		Granularity: "hour",
	})

	if respHourly.TotalTurns != 3 {
		t.Errorf("expected 3 total turns, got %d", respHourly.TotalTurns)
	}
	if len(respHourly.Increments) < 2 {
		t.Errorf("expected at least 2 hourly increments, got %d", len(respHourly.Increments))
	}

	// 2. Daily breakdown
	respDaily := sc.TimeBreakdown(TimeBreakdownFilter{
		Granularity: "day",
	})

	if respDaily.TotalTurns != 3 {
		t.Errorf("expected 3 total turns in daily breakdown, got %d", respDaily.TotalTurns)
	}
	if len(respDaily.Increments) != 2 {
		t.Errorf("expected 2 distinct day increments (today and yesterday), got %d", len(respDaily.Increments))
	}

	// 3. Project Filter
	respFilterRepo := sc.TimeBreakdown(TimeBreakdownFilter{
		Granularity: "day",
		Repo:        "dotfiles",
	})
	if respFilterRepo.TotalTurns != 1 {
		t.Errorf("expected 1 turn matching dotfiles repo, got %d", respFilterRepo.TotalTurns)
	}

	// 4. Model Type Filter
	respFilterModelType := sc.TimeBreakdown(TimeBreakdownFilter{
		Granularity: "day",
		ModelType:   "deepseek",
	})
	if respFilterModelType.TotalTurns != 1 {
		t.Errorf("expected 1 turn matching deepseek model type, got %d", respFilterModelType.TotalTurns)
	}
}

func TestSessionCacheTimeIncrementDetail(t *testing.T) {
	tmpDir := t.TempDir()
	cachePath := filepath.Join(tmpDir, "test_cache.json")

	sc, err := NewSessionCache(cachePath)
	if err != nil {
		t.Fatalf("failed to create session cache: %v", err)
	}

	fixedTime := time.Date(2026, 10, 13, 14, 15, 0, 0, time.UTC)
	sc.BackfillTurn("sess-alpha", &CachedTurn{
		ID:        "t-alpha-1",
		Timestamp: fixedTime,
		Repo:      "projects/tokenbadger",
		Role:      "coordinator",
		Provider:  "openai-codex",
		Model:     "gpt-6.1-sol",
		Input:     1200,
		Output:    300,
		CacheRead: 4000,
		Cost:      0.03,
	})

	periodStr := "2026-10-13 14:00"
	detail := sc.TimeIncrementDetail(periodStr, TimeBreakdownFilter{
		Granularity: "hour",
	})

	if detail.TotalTurns != 1 {
		t.Errorf("expected 1 turn in detail, got %d", detail.TotalTurns)
	}
	if len(detail.Sessions) != 1 {
		t.Fatalf("expected 1 session in detail, got %d", len(detail.Sessions))
	}
	if detail.Sessions[0].Repo != "projects/tokenbadger" {
		t.Errorf("expected repo projects/tokenbadger, got %s", detail.Sessions[0].Repo)
	}
	if len(detail.Models) != 1 || detail.Models[0].Model != "gpt-6.1-sol" {
		t.Errorf("expected gpt-6.1-sol model stats, got %+v", detail.Models)
	}
}

func TestInferRepoBothLayouts(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	cases := []struct {
		path string
		want string
	}{
		{"/ctx/code/example-repo/.yolo/home/pi/agent/sessions/x.jsonl", "code/example-repo"},
		{"/ctx/projects/tokenbadger/.pi/agent/sessions/x.jsonl", "projects/tokenbadger"},
		{"/ctx/.dotfiles/.pi/agent/sessions/x.jsonl", "dotfiles"},
		{filepath.Join(home, "code", "example-repo", ".pi", "agent", "sessions", "x.jsonl"), "code/example-repo"},
		{filepath.Join(home, "projects", "tokenbadger", ".yolo", "home", "pi", "agent", "sessions", "x.jsonl"), "projects/tokenbadger"},
		{filepath.Join(home, ".dotfiles", ".pi", "agent", "sessions", "x.jsonl"), "dotfiles"},
		{"/workspace/.pi/agent/sessions/x.jsonl", "workspace"},
		{"/var/tmp/unrelated/x.jsonl", "other"},
	}
	for _, c := range cases {
		if got := inferRepo(c.path); got != c.want {
			t.Errorf("inferRepo(%q) = %q, want %q", c.path, got, c.want)
		}
	}
}
