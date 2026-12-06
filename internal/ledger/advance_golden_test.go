package ledger

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
)

// goldenRepricing is the hash of fact.reprice over a fixed corpus and catalog, together with flexOnly's
// patterns and dates, per advanceRules. A change means the ledger now turns the same fact into a different
// price with no catalog change, so fingerprints recorded by older code must not be trusted.
var goldenRepricing = map[int]string{1: "7343ec88b36da086e0b1c9b8352e8bd02328cbf0158f5c4e1c741d46eee6cf29",
	2: "1209e48ca7f9427cdeabba6d303af4e9db8f5af7fadd63ad0f99632b507af06b",
	// A per-token provider's cache writes recorded by lifetime are priced at its one cache-write rate.
	3: "c4103851ecfe6beb1d501b6c4a9432d20a625c0d51dab33dbe6d40e98c700898"}

func TestRepricingGolden(t *testing.T) {
	cat := providerCatalogOf(t, "golden", []string{
		catRow("anthropic.claude-g-1", "global", "1", `,"tier":"priority","rate_id":"g:prio"`),
		catRow("anthropic.claude-g-1", "us_geo", "1.1", ""),
		catRow("anthropic.claude-g-1", "global", "3", `,"rate_id":"g:long","effective_from":"2026-11-16","long_context_threshold":1000,
		 "long_multipliers":{"input":"2"}`),
		catRow("anthropic.claude-g-1", "global", "1", `,"rate_id":"g:early","effective_before":"2026-11-16"`),
		catRow("openai.gpt-9", "global", "1", `,"cache_write":{"30m":"2.5"}`),
		catRow("moonshotai.kimi-k3", "global", "1", ""),
		catRow("moonshotai.kimi-k3", "global", "0.5", `,"tier":"flex","rate_id":"k3:flex"`),
		catRow("moonshotai.kimi-k3.1", "global", "1", ""),
		catRow("moonshotai.kimi-k3.1", "global", "0.5", `,"tier":"flex","rate_id":"k31:flex"`)}, []string{
		// Copilot's rates, by exact model id: a single cache-write duration, a long-context row and an end.
		catRow("gpt-9", "copilot", "3", `,"rate_id":"cp:gpt","cache_write":{"5m":"2.5"}`),
		catRow("claude-g-1", "copilot", "4", `,"rate_id":"cp:g","effective_before":"2026-11-16","long_context_threshold":1000,
		 "long_multipliers":{"input":"2","output":"1.5","cache_read":"2","cache_write":"2"}`)})
	h := sha256.New()
	var times []nint
	for _, f := range flexOnly {
		fmt.Fprintf(h, "flex %s %d\n", f.model, f.since.UnixMilli())
		times = append(times, some(f.since.UnixMilli()-1), some(f.since.UnixMilli()))
	}
	times = append(times, nint{}, some(time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC).UnixMilli()), some(time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC).UnixMilli()))
	sels := [][2]string{{"claude-g-1", ""}, {"claude-g-1", "us.anthropic.claude-g-1"}, {"us.anthropic.claude-g-1", ""},
		{"claude-g-1", "us.nothing"}, {"gpt-9", ""}, {"gpt-9", "global.openai.gpt-9"}, {"moonshotai.kimi-k3", ""},
		{"us.moonshotai.kimi-k3", ""}, {"moonshotai.kimi-k3.1", ""}, {"pi:moonshotai.kimi-k3", ""}, {"mystery", ""}, {"", ""}}
	toks := [][nTok]nint{
		{some(10), some(20), some(30), some(40), some(50), nint{}},
		{some(10), some(20), some(3000), some(0), some(0), nint{}},
		{some(10), some(20), some(30), nint{}, nint{}, some(60)},
		{some(10), some(20), some(30), some(5), nint{}, some(60)},
		{some(10), some(20), some(30), nint{}, nint{}, nint{}},
		{nint{}, some(20), some(30), some(0), some(0), nint{}},
		// Prompts of 999, 1000 and 1001 tokens around g:long's threshold of 1000, split and unsplit.
		{some(900), some(20), some(99), some(0), some(0), nint{}},
		{some(900), some(20), some(100), some(0), some(0), nint{}},
		{some(900), some(20), some(101), some(0), some(0), nint{}},
		{some(900), some(20), some(40), nint{}, nint{}, some(60)},
	}
	n := 0
	seen := map[string]bool{}
	for _, harness := range []event.Harness{event.Claude, event.Pi} {
		for _, bedrock := range []bool{false, true} {
			for _, other := range []string{"", "github-copilot"} {
				for _, sel := range sels {
					for _, tier := range []string{"", "standard", "flex", "priority"} {
						for _, at := range times {
							for _, tok := range toks {
								f := fact{harness: string(harness), bedrock: bedrock, otherProvider: other, at: at, tok: tok,
									sel: modelSel{model: sel[0], wire: sel[1], tier: tier}}
								f.unknown = f.unknownCounter()
								f.reprice(cat)
								fmt.Fprintf(h, "%s %v %q %q %q %q %+v %v | %s %v %d %q %q %q %q %v %v %v\n", harness, bedrock, other, sel[0], sel[1], tier,
									at, tok, f.channel, f.priced, f.cost, f.reason, f.rateID, f.revision, f.route, f.routeAssumed, f.inferred, f.longContext)
								seen[fmt.Sprintf("%s %v %s %v %v %v", f.channel, f.priced, f.reason, f.routeAssumed, f.inferred, f.longContext)] = true
								if tier == "" && (f.rateID == "k3:flex" || f.rateID == "k31:flex") {
									seen["flex inferred "+f.rateID] = true
								}
								if f.longContext {
									seen["long context"] = true
								}
								if f.channel == chanSubscription && f.route == "copilot" {
									seen[fmt.Sprintf("copilot priced %v %s", f.priced, f.reason)] = true
								}
								n++
							}
						}
					}
				}
			}
		}
	}
	if !seen["flex inferred k3:flex"] || !seen["flex inferred k31:flex"] || !seen["long context"] || len(seen) < 12 ||
		!seen["copilot priced true "] || !seen["copilot priced false model-not-in-catalog"] ||
		!seen["copilot priced false effective-rate-unknown"] {
		t.Errorf("the corpus reaches only %d outcomes: %v", len(seen), seen)
	}
	got := hex.EncodeToString(h.Sum(nil))
	if want := goldenRepricing[advanceRules]; got != want {
		t.Errorf("pricing behavior changed: bump the constant and record the new hash (advanceRules %d, %d facts): got %s, want %s",
			advanceRules, n, got, want)
	}
}
