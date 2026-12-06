package price

import (
	"fmt"
	"strings"
	"testing"
)

// fpCatalog builds a catalog from entry JSON objects joined into one revision.
func fpCatalog(t *testing.T, revision string, entries ...string) *Catalog {
	t.Helper()
	c, err := Load([]byte(fmt.Sprintf(`{"revision":%q,"per_tokens":1000000,"entries":[%s]}`, revision, strings.Join(entries, ","))))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func entryJSON(model, route, extra string) string {
	return fmt.Sprintf(`{"model":%q,"route":%q,"tier":"standard","effective_from":null,"input":"1","output":"2",
	 "cache_read":"0.1","cache_write":{"5m":"1.25","1h":"2"},"long_context_threshold":null,"rate_id":"%s:%s"%s}`,
		model, route, model, route, extra)
}

func TestFingerprintsIgnoreCosmeticFieldsAndRowOrder(t *testing.T) {
	a := fpCatalog(t, "a", entryJSON("m.one", "global", ""), entryJSON("m.one", "us_geo", ""), entryJSON("m.two", "global", ""))
	b := fpCatalog(t, "b", entryJSON("m.two", "global", `,"source_url":"https://example.invalid/x","checked_on":"2026-01-01","confidence":"low","note":"n"`),
		entryJSON("m.one", "us_geo", ""), entryJSON("m.one", "global", `,"input":"1.0"`))
	fa, fb := a.Fingerprints(), b.Fingerprints()
	if len(fa) != 2 || len(fb) != 2 {
		t.Fatalf("fingerprints %v %v", fa, fb)
	}
	for m := range fa {
		if fa[m] == "" || fa[m] != fb[m] {
			t.Errorf("%s: %q != %q", m, fa[m], fb[m])
		}
	}
	if fa["m.one"] == fa["m.two"] {
		t.Error("different models share a fingerprint")
	}
}

func TestFingerprintsSeeEveryPricingField(t *testing.T) {
	base := fpCatalog(t, "a", entryJSON("m.one", "global", "")).Fingerprints()["m.one"]
	for name, extra := range map[string]string{
		"input":            `,"input":"1.5"`,
		"output":           `,"output":"3"`,
		"cache read":       `,"cache_read":"0.2"`,
		"cache write rate": `,"cache_write":{"5m":"1.5","1h":"2"}`,
		"cache durations":  `,"cache_write":{"30m":"2"}`,
		"tier":             `,"tier":"flex"`,
		"effective from":   `,"effective_from":"2026-01-01"`,
		"effective before": `,"effective_before":"2026-01-01T00:00:00Z"`,
		"long threshold":   `,"long_context_threshold":200000`,
		"long multipliers": `,"long_context_threshold":200000,"long_multipliers":{"input":"2"}`,
		"rate id":          `,"rate_id":"other"`,
	} {
		row := entryJSON("m.one", "global", extra)
		got := fpCatalog(t, "b", row).Fingerprints()["m.one"]
		if got == base {
			t.Errorf("%s: fingerprint unchanged", name)
		}
	}
	if got := fpCatalog(t, "b", entryJSON("m.one", "us_geo", "")).Fingerprints()["m.one"]; got == base {
		t.Error("route: fingerprint unchanged")
	}
	if got := fpCatalog(t, "b", entryJSON("m.one", "global", ""), entryJSON("m.one", "us_geo", "")).Fingerprints()["m.one"]; got == base {
		t.Error("added row: fingerprint unchanged")
	}
	l1 := fpCatalog(t, "b", entryJSON("m.one", "global", `,"long_context_threshold":200000,"long_multipliers":{"input":"2"}`)).Fingerprints()["m.one"]
	l2 := fpCatalog(t, "b", entryJSON("m.one", "global", `,"long_context_threshold":200000,"long_multipliers":{"input":"2","output":"1.5"}`)).Fingerprints()["m.one"]
	if l1 == l2 {
		t.Error("long multiplier set: fingerprint unchanged")
	}
}

func TestResolvesSame(t *testing.T) {
	c := fpCatalog(t, "new", entryJSON("anthropic.claude-x-1", "global", ""), entryJSON("openai.gpt-9", "global", ""), entryJSON("vendor.y", "us_geo", ""))
	known := func(ms ...string) map[string]bool {
		k := map[string]bool{}
		for _, m := range ms {
			k[m] = true
		}
		return k
	}
	all := known("anthropic.claude-x-1", "openai.gpt-9", "vendor.y")
	for _, tc := range []struct {
		name, model, wire string
		old               map[string]bool
		want              string
		same              bool
	}{
		{"same set", "claude-x-1", "", all, "anthropic.claude-x-1", true},
		{"same set with route", "us.vendor.y", "", all, "vendor.y", true},
		{"bare gpt gains its prefix only when known", "gpt-9", "", known("anthropic.claude-x-1", "vendor.y"), "openai.gpt-9", false},
		{"route prefix counts only for a known remainder", "us.vendor.y", "", known("anthropic.claude-x-1"), "vendor.y", false},
		{"wire route depends on a model added since", "claude-x-1", "us.vendor.y", known("anthropic.claude-x-1"), "anthropic.claude-x-1", false},
		{"unrelated model added", "claude-x-1", "global.anthropic.claude-x-1", known("anthropic.claude-x-1"), "anthropic.claude-x-1", true},
		{"unknown both times", "mystery", "", known(), "mystery", true},
	} {
		got, same := c.ResolvesSame(tc.old, tc.model, tc.wire)
		if got != tc.want || same != tc.same {
			t.Errorf("%s: got %q %v, want %q %v", tc.name, got, same, tc.want, tc.same)
		}
	}
	if ids := c.RateIDs("vendor.y"); len(ids) != 1 || ids[0] != "vendor.y:us_geo" {
		t.Errorf("rate ids %v", ids)
	}
}
