package pricing

import (
	"os"
	"strconv"
	"strings"
	"testing"
)

// TestResolveCardDefaultAndBogus: empty means the default; an unknown
// version fails loudly so a deep link that pins a card cannot silently
// price with another one.
func TestResolveCardDefaultAndBogus(t *testing.T) {
	c, err := ResolveCard("")
	if err != nil || c.Version != DefaultCardVersion {
		t.Fatalf("ResolveCard(\"\") = %+v, %v", c, err)
	}
	if _, err := ResolveCard("nope@2026-01-01"); err == nil {
		t.Fatal("unknown card version resolved")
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
