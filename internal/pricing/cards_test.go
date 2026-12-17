package pricing

import (
	"os"
	"strconv"
	"strings"
	"testing"
)

// TestResolveCardExplicitAndOptional: empty string fails ResolveCard (no silent
// default card), ResolveOptionalCard("") returns (nil, nil), CardVersion(nil) is
// empty, and an unknown version still fails loudly.
func TestResolveCardExplicitAndOptional(t *testing.T) {
	if _, err := ResolveCard(""); err == nil {
		t.Fatal("ResolveCard(\"\") should fail without a silent default card")
	}
	if c, err := ResolveOptionalCard(""); err != nil || c != nil {
		t.Fatalf("ResolveOptionalCard(\"\") = %+v, %v; want nil, nil", c, err)
	}
	if v := CardVersion(nil); v != "" {
		t.Fatalf("CardVersion(nil) = %q, want empty", v)
	}
	if _, err := ResolveOptionalCard("nope@2026-01-01"); err == nil {
		t.Fatal("unknown card version resolved")
	}
	c, err := ResolveOptionalCard("kilo@2026-10-21")
	if err != nil || c == nil || CardVersion(c) != "kilo@2026-10-21" {
		t.Fatalf("ResolveOptionalCard(kilo) = %+v, %v", c, err)
	}
	versions := CardVersions()
	if len(versions) < 2 {
		t.Fatalf("CardVersions = %v, want the two pinned cards", versions)
	}
}

// TestCardValuesMatchReference pins every card value to a row of
// docs/reference/rate-cards.md, so a metered dollar is traceable to a card
// and a card to a published rate.
func TestCardValuesMatchReference(t *testing.T) {
	doc, err := os.ReadFile("../../docs/reference/rate-cards.md")
	if err != nil {
		t.Fatalf("read rate cards: %v", err)
	}
	text := string(doc)
	for _, version := range CardVersions() {
		c, err := ResolveCard(version)
		if err != nil {
			t.Fatalf("ResolveCard(%q): %v", version, err)
		}
		row := formatRates(c)
		if !strings.Contains(text, row) {
			t.Fatalf("card %s row %q not found in docs/reference/rate-cards.md", version, row)
		}
	}
}

// formatRates renders the three rates as the reference table's cells:
// "| 0.300 | 1.200 | 0.006 |".
func formatRates(c Card) string {
	cell := func(v float64) string { return strconv.FormatFloat(v, 'f', 3, 64) }
	return "| " + cell(c.InputPerM) + " | " + cell(c.OutputPerM) + " | " + cell(c.CacheReadPerM) + " |"
}
