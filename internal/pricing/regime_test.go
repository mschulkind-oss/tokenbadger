package pricing

import "testing"

// TestRegimeOfTable is the partition: metered/marketplace routes never
// share a mix with subscription routes, and an unclassifiable row is
// unknown rather than guessed.
func TestRegimeOfTable(t *testing.T) {
	cases := []struct {
		provider, model string
		want            Regime
	}{
		{"openrouter", "deepseek/deepseek-v4.1-flash", RegimeMarketplace},
		{"StreamLake", "deepseek/deepseek-v4.1-flash:floor", RegimeMarketplace},
		{"", "deepseek-v4.1-flash:floor", RegimeMarketplace},
		{"kilo", "deepseek/deepseek-v4.1-flash", RegimeMarketplace},
		{"deepseek", "deepseek-v4.1-flash", RegimeMetered},
		{"openai-codex", "gpt-5.1-codex", RegimeSubscription},
		{"anthropic", "claude-opus-4", RegimeSubscription},
		{"metamuse", "muse-coder", RegimeSubscription},
		{"", "unknown", RegimeUnknown},
		{"", "", RegimeUnknown},
	}
	for _, c := range cases {
		if got := RegimeOf(c.provider, c.model); got != c.want {
			t.Fatalf("RegimeOf(%q, %q) = %q, want %q", c.provider, c.model, got, c.want)
		}
	}
}

// TestRegimeOfIsNotEra is the fence: the classifier is billing regime, not
// the pre/post-pinning split, so no era date can change its answer.
func TestRegimeOfIsNotEra(t *testing.T) {
	for _, m := range []string{"deepseek-v4.1-flash", "gpt-6-astra"} {
		if got := RegimeOf("openrouter", m); got != RegimeMarketplace {
			t.Fatalf("RegimeOf(openrouter, %q) = %q", m, got)
		}
	}
}

// TestModelFamilyTableIsLiteral pins PA-11 with literal outputs: exactly the
// four deployed aliases fold, and the floor spellings stay their own family.
// A widened table fails this test, which is the guard B1 asked for.
func TestModelFamilyTableIsLiteral(t *testing.T) {
	cases := map[string]string{
		"deepseek-flash":                        "deepseek-v4.1-flash",
		"deepseek-v4.1-flash":                   "deepseek-v4.1-flash",
		"deepseek/deepseek-v4.1-flash":          "deepseek-v4.1-flash",
		"deepseek/deepseek-v4.1-flash-20260910": "deepseek-v4.1-flash",
		"deepseek-floor":                        "deepseek-floor",
		"deepseek/deepseek-v4.1-flash:floor":    "deepseek/deepseek-v4.1-flash:floor",
		"deepseek/deepseek-v4":                  "deepseek/deepseek-v4",
		"unknown-slug":                          "unknown-slug",
	}
	for model, want := range cases {
		if got := ModelFamily(model); got != want {
			t.Fatalf("ModelFamily(%q) = %q, want %q", model, got, want)
		}
	}
}
