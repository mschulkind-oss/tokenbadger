package activityquota

import "testing"

func TestProjectionAccountCountBoundary(t *testing.T) {
	s := Initial("live", "ready")
	for i := 0; i < 300; i++ {
		s.Accounts = append(s.Accounts, Account{Provider: "claude", AccountKey: "small", AccountLabel: "small", Identity: "unverified", Coverage: "supported", Freshness: "unknown"})
	}
	s, _ = boundedProjection(s, History{})
	if len(s.Accounts) > 256 || !s.Retention.Truncated {
		t.Fatalf("accounts=%d truncated=%t", len(s.Accounts), s.Retention.Truncated)
	}
}
