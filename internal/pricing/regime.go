package pricing

import "strings"

// RegimeOf decides whether a row is metered, marketplace, subscription or
// unknown (PA-10). It replaces the ad-hoc pay-as-you-go substring test in
// internal/quota/session_cache.go with one table, and `unknown` is a real
// answer: a row the table cannot classify lands in neither subset, is
// counted, and nulls blended rather than being guessed into a regime.
//
// Billing regime, never the pre/post-pinning era split: no boundary date,
// no era literal, nothing from internal/aggregate.
//
// PA-provisional and reversible: the table is data, and the observations
// carry no credential metadata, so a new route is a table row (or owner
// data), not a code change to the arithmetic.
var (
	// marketplaceRoutes are resale routes: a card prices them.
	marketplaceRoutes = []string{"openrouter", "streamlake", "together", "fireworks", "deepinfra", "kilo", "floor"}
	// meteredRoutes are direct provider bills.
	meteredRoutes = []string{"deepseek", "mimo", "direct", "bedrock", "amazon-bedrock", "github-copilot", "copilot"}
	// subscriptionRoutes are subscription-billed CLIs and plans; their usage
	// prices to shadow (fee ÷ capacity), never to a card.
	subscriptionRoutes = []string{"openai-codex", "codex", "metamuse", "muse", "antigravity", "anthropic", "claude", "gemini", "meta"}
)

func matchesAny(haystack string, needles []string) bool {
	h := strings.ToLower(haystack)
	for _, n := range needles {
		if strings.Contains(h, n) {
			return true
		}
	}
	return false
}

// RegimeOf classifies a row from the provider and model it carries.
func RegimeOf(provider, model string) Regime {
	// Match explicit provider first so metered providers (e.g. bedrock,
	// github-copilot) and subscription providers (e.g. metamuse) are not
	// misclassified by model-name substrings (e.g. claude, mimo-coder).
	if matchesAny(provider, marketplaceRoutes) {
		return RegimeMarketplace
	}
	if matchesAny(provider, meteredRoutes) {
		return RegimeMetered
	}
	if matchesAny(provider, subscriptionRoutes) {
		return RegimeSubscription
	}
	// Fall back to model-name substring matching when provider is absent/unknown.
	if matchesAny(model, marketplaceRoutes) {
		return RegimeMarketplace
	}
	if matchesAny(model, meteredRoutes) {
		return RegimeMetered
	}
	if matchesAny(model, subscriptionRoutes) {
		return RegimeSubscription
	}
	return RegimeUnknown
}

// modelAliases is the one model-family alias table (PA-11). It is pinned to
// exactly the four aliases the landed report/aggregate tables fold: widening
// it would move `compare` and `performance` numbers (the floor rows merge),
// so a wider fold is an owner follow-up, not a code change here.
var modelAliases = map[string]string{
	"deepseek-flash":                        "deepseek-v4.1-flash",
	"deepseek-v4.1-flash":                   "deepseek-v4.1-flash",
	"deepseek/deepseek-v4.1-flash":          "deepseek-v4.1-flash",
	"deepseek/deepseek-v4.1-flash-20260910": "deepseek-v4.1-flash",
}

// ModelFamily maps one model string to its family by exact alias lookup, never
// substring matching: "deepseek-floor" and "deepseek/deepseek-v4.1-flash:floor"
// pass through as their own families.
func ModelFamily(model string) string {
	if fam, ok := modelAliases[model]; ok {
		return fam
	}
	return model
}

// ClassifyModelType classifies a model identifier into a canonical model family.
func ClassifyModelType(model string) string {
	m := strings.ToLower(model)
	switch {
	case strings.Contains(m, "gpt-6") || strings.Contains(m, "astra") || strings.Contains(m, "sol") || strings.Contains(m, "luna") || strings.Contains(m, "codex"):
		return "gpt-6"
	case strings.Contains(m, "deepseek"):
		return "deepseek"
	case strings.Contains(m, "mimo") || strings.Contains(m, "muse") || strings.Contains(m, "meta"):
		return "muse"
	case strings.Contains(m, "claude") || strings.Contains(m, "sonnet") || strings.Contains(m, "haiku") || strings.Contains(m, "opus"):
		return "claude"
	case strings.Contains(m, "gemini"):
		return "gemini"
	case strings.Contains(m, "qwen"):
		return "qwen"
	default:
		return "other"
	}
}
