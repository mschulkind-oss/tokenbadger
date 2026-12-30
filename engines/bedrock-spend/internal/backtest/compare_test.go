package backtest

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/mschulkind-oss/bedrock-spend/internal/spend"
)

func TestCompareMissingOptionalAndNoRowNotZero(t *testing.T) {
	r, s, sh, e, eh := fixtures(t)
	editCSV(t, r, func(rows [][]string) [][]string {
		for _, row := range rows[1:] {
			row[14] = ""
		}
		return rows
	})
	c, err := compare(r, s, sh, e, eh, "delivery-a.json", "")
	if err != nil {
		t.Fatal(err)
	}
	net := c.Cohorts[0].Net
	if net.BilledKnown != "0" || net.BilledComplete != nil || net.CompleteDelta != nil || net.Missing != 4 {
		t.Fatal(net)
	}
	r, s, sh, e, eh = fixtures(t)
	editCSV(t, r, func(rows [][]string) [][]string { return rows[:1] })
	c, err = compare(r, s, sh, e, eh, "delivery-a.json", "")
	if err != nil {
		t.Fatal(err)
	}
	if c.BillingState != "no-observed-row" || c.Cohorts[0].Unblended.KnownDelta != nil {
		t.Fatal(c.BillingState)
	}
	r, s, sh, e, eh = fixtures(t)
	editCSV(t, r, func(rows [][]string) [][]string {
		for _, row := range rows[1:] {
			if row[10] == "Usage" {
				row[8] = "0"
				row[11] = "0"
				row[14] = "0"
				row[15] = "0"
			}
		}
		return rows
	})
	c, err = compare(r, s, sh, e, eh, "delivery-a.json", "")
	if err != nil {
		t.Fatal(err)
	}
	if c.BillingState != "zero" || *c.Cohorts[0].Unblended.CompleteDelta != "-0.01485" {
		t.Fatal(c.BillingState)
	}
}
func TestCompareAllChargeTypesAndCurrency(t *testing.T) {
	for _, typ := range []string{"Credit", "Refund", "Tax", "Fee", "DiscountedUsage", "BundledDiscount", "SavingsPlanCoveredUsage", "SavingsPlanNegation", "UnknownType", "usage"} {
		t.Run(typ, func(t *testing.T) {
			r, s, sh, e, eh := fixtures(t)
			editCSV(t, r, func(rows [][]string) [][]string {
				for _, row := range rows[1:] {
					row[10] = typ
					row[11] = "-0.002"
				}
				return rows
			})
			c, err := compare(r, s, sh, e, eh, "delivery-a.json", "")
			if err != nil {
				t.Fatal(err)
			}
			if c.Cohorts[0].Unblended.Rows != 0 || c.Residuals.ByLineType[typ]["USD"] != "-0.012" {
				t.Fatal(c.Residuals)
			}
		})
	}
	r, s, sh, e, eh := fixtures(t)
	editCSV(t, r, func(rows [][]string) [][]string {
		for _, row := range rows[1:] {
			row[9] = "EUR"
		}
		return rows
	})
	c, err := compare(r, s, sh, e, eh, "delivery-a.json", "")
	if err != nil {
		t.Fatal(err)
	}
	if c.Cohorts[0].Unblended.Rows != 0 || len(c.Residuals.UnmatchedBilling) != 1 || c.Residuals.UnmatchedBilling[0].Reason != "currency-mismatch" {
		t.Fatal(c.Residuals)
	}
}
func TestCompareMappingResidualsAndMutationOracle(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*scope)
	}{{"absent", func(s *scope) { s.Bindings = nil }}, {"ambiguous", func(s *scope) { s.Bindings = append(s.Bindings, s.Bindings[0]) }}, {"unknown-unit", func(s *scope) {
		for i := range s.Meters {
			s.Meters[i].Source.Unit = "unknown"
		}
	}}, {"model", func(s *scope) { s.Bindings[0].Dimensions.Model = "another.model" }}, {"region", func(s *scope) { s.Bindings[0].Dimensions.BillingRegion = "another-region" }}, {"ttl", func(s *scope) {
		for i := range s.Meters {
			s.Meters[i].CacheWriteTTL = nil
		}
	}}} {
		t.Run(tc.name, func(t *testing.T) {
			r, s, sh, e, eh := fixtures(t)
			tc.mutate(&s)
			c, err := compare(r, s, sh, e, eh, "delivery-a.json", "")
			if err != nil {
				t.Fatal(err)
			}
			if len(c.Residuals.UnmatchedBilling) == 0 {
				t.Fatal("missing residual")
			}
		})
	}
	r, s, sh, e, eh := fixtures(t)
	s.Meters[0].TokenMultiplier = "2000"
	c, err := compare(r, s, sh, e, eh, "delivery-a.json", "")
	if err != nil {
		t.Fatal(err)
	}
	if *c.Cohorts[0].Meter["input"].CompleteDelta != "1000" {
		t.Fatal("mutated unit not detected")
	}
}
func TestCompareNegativeUsageDuplicatesPartialAndPrivacy(t *testing.T) {
	r, s, sh, e, eh := fixtures(t)
	editCSV(t, r, func(rows [][]string) [][]string {
		for _, row := range rows[1:] {
			if row[10] == "Usage" {
				row[11] = "-0.001"
			}
		}
		return rows
	})
	c, err := compare(r, s, sh, e, eh, "delivery-a.json", "")
	if err != nil {
		t.Fatal(err)
	}
	if c.Cohorts[0].Unblended.BilledKnown != "-0.004" {
		t.Fatal(c.Cohorts)
	}
	r, s, sh, e, eh = fixtures(t)
	editCSV(t, r, func(rows [][]string) [][]string { return append(rows, rows[1]) })
	c, err = compare(r, s, sh, e, eh, "delivery-a.json", "")
	if err != nil {
		t.Fatal(err)
	}
	if c.Cohorts[0].Unblended.BilledKnown != "0.01845" {
		t.Fatal("deduplicated")
	}
	e.Cohorts[0].Pricing.CompleteUSD = nil
	e.Cohorts[0].Pricing.Partial = true
	e.Cache.Diagnostics = map[string]int64{"SECRET-DIAGNOSTIC": 1}
	e.Cohorts[0].Pricing.Reasons = map[string]int64{"SECRET-REASON": 2}
	if err = projectEstimate(&e); err != nil {
		t.Fatal(err)
	}
	c, err = compare(r, s, sh, e, eh, "", "")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(c)
	if contains(string(raw), "SECRET-") {
		t.Fatal("privacy")
	}
}

func TestCompareIncompatiblePriorFailsClosed(t *testing.T) {
	r, s, sh, e, eh := fixtures(t)
	c, err := compare(r, s, sh, e, eh, "delivery-a.json", "")
	if err != nil {
		t.Fatal(err)
	}
	c.ScopeHash = "wrong"
	writeJSON(t, r, "prior.json", c)
	if _, err = compare(r, s, sh, e, eh, "delivery-b.json", "prior.json"); err == nil {
		t.Fatal("scope accepted")
	}
	c.ScopeHash = sh
	c.Cohorts[0].Net.BilledKnown = "NaN"
	writeJSON(t, r, "prior.json", c)
	if _, err = compare(r, s, sh, e, eh, "delivery-b.json", "prior.json"); err == nil {
		t.Fatal("invalid amount accepted")
	}
}

func TestCompareSharedResidualKeyCap(t *testing.T) {
	r, s, sh, e, eh := fixtures(t)
	editCSV(t, r, func(rows [][]string) [][]string {
		for _, row := range rows[1:] {
			row[10] = "Tax"
		}
		return rows
	})
	r.keys = maxKeys - 2
	if _, err := compare(r, s, sh, e, eh, "delivery-a.json", ""); err == nil || err.Error() != "bound-exceeded" {
		t.Fatal(err)
	}
}

func TestComparePrimaryZeroRequiresEveryObservedAmountExplicitlyZero(t *testing.T) {
	for _, tc := range []struct {
		name    string
		amounts []string
		missing int64
		state   string
	}{{"all-blank", []string{"", "", "", ""}, 4, "observed"}, {"blank-and-zero", []string{"0", "", "0", ""}, 2, "observed"}, {"offsetting-nonzero", []string{"0.003", "-0.003", "0", "0"}, 0, "observed"}, {"explicit-zero", []string{"0", "0e2", "-0.000", "0.0"}, 0, "zero"}} {
		t.Run(tc.name, func(t *testing.T) {
			r, s, sh, e, eh := fixtures(t)
			next := 0
			editCSV(t, r, func(rows [][]string) [][]string {
				for _, row := range rows[1:] {
					if row[10] == "Usage" {
						row[11] = tc.amounts[next]
						next++
					}
				}
				return rows
			})
			c, err := compare(r, s, sh, e, eh, "delivery-a.json", "")
			if err != nil {
				t.Fatal(err)
			}
			v := c.Cohorts[0]
			if c.BillingState != tc.state || v.Unblended.Missing != tc.missing || v.Unblended.BilledKnown != "0" {
				t.Fatalf("state=%s primary=%+v", c.BillingState, v.Unblended)
			}
			if tc.missing > 0 {
				if v.Unblended.BilledComplete != nil || v.Unblended.CompleteDelta != nil || v.Unblended.RelativeDelta != nil || !containsFlag(v.Flags, "partial") {
					t.Fatal(v)
				}
			} else if v.Unblended.BilledComplete == nil || *v.Unblended.BilledComplete != "0" {
				t.Fatal(v)
			}
			if c.CostBasis != "unblended-Usage-lines" || c.SourcePrecision != "cur2-declared-double-csv-preserved" || c.CoverageComplete || c.InvoiceCoverageComplete || v.Public.BilledKnown != "0.01485" || v.Net.BilledKnown != "0.013365" {
				t.Fatal(c)
			}
		})
	}
}
func containsFlag(flags []string, want string) bool {
	for _, flag := range flags {
		if flag == want {
			return true
		}
	}
	return false
}

func TestComparePendingNotAdmittedEmptyDelivery(t *testing.T) {
	for _, delivery := range []string{"", "delivery-a.json"} {
		t.Run(fmt.Sprint("delivery=", delivery), func(t *testing.T) {
			r, s, sh, e, eh := fixtures(t)
			editCSV(t, r, func(rows [][]string) [][]string { return rows[:1] })
			e.Cache.Complete = false
			e.Cohorts[0].Pricing.Partial = true
			e.Cohorts[0].Pricing.CompleteUSD = nil
			e.UnmatchedSelected = []unmatchedLocal{{Reason: "unmatchable-mapping", Currency: "USD", KnownUSD: "0.002", Rows: 1, Tokens: map[string]*int64{}, Missing: map[string]int64{}}}
			c, err := compare(r, s, sh, e, eh, delivery, "")
			if err != nil {
				t.Fatal(err)
			}
			wantNoRow := delivery != ""
			state := "pending"
			if wantNoRow {
				state = "no-observed-row"
			}
			if c.BillingState != state || containsFlag(c.Cohorts[0].Flags, "no-observed-row") != wantNoRow || (len(c.Residuals.UnmatchedEstimate) > 0) != wantNoRow {
				t.Fatalf("state=%s flags=%v residual=%+v", c.BillingState, c.Cohorts[0].Flags, c.Residuals)
			}
			if !containsFlag(c.Cohorts[0].Flags, "partial") || c.Cache.Complete || len(c.UnmatchedSelected) != 1 || c.UnmatchedSelected[0].KnownUSD != "0.002" || c.Cohorts[0].Unblended.KnownDelta != nil {
				t.Fatal(c)
			}
		})
	}
}

func TestCompareCacheWrite30mTTL(t *testing.T) {
	r, s, sh, e, eh := fixtures(t)
	ttl30m := "30m"
	for i := range s.Meters {
		if s.Meters[i].Meter == "cacheWrite" {
			s.Meters[i].CacheWriteTTL = &ttl30m
		}
	}
	c, err := compare(r, s, sh, e, eh, "delivery-a.json", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Residuals.UnmatchedBilling) != 0 {
		t.Fatalf("unexpected unmatched billing for 30m cacheWrite TTL: %+v", c.Residuals.UnmatchedBilling)
	}
}

func TestExportAndCompareCacheWrite30mTTL(t *testing.T) {
	root, s := syntheticDB(t)
	ttl30m := "30m"
	for i := range s.Meters {
		if s.Meters[i].Meter == "cacheWrite" {
			s.Meters[i].CacheWriteTTL = &ttl30m
		}
	}
	mutateSyntheticDB(t, root, func(db *sql.DB) {
		if _, err := db.Exec(`DELETE FROM selected_requests; DELETE FROM priced_requests;`); err != nil {
			t.Fatal(err)
		}
		event := spend.Event{
			EventID: "EVT-30M", Agent: "pi", Kind: "message",
			Provider: text("amazon-bedrock"), Model: text("global.synthetic.model.v1"),
			Timestamp: text("2026-10-01T01:00:00Z"),
			Tokens:    spend.Tokens{Input: integer(1000), Output: integer(500), CacheRead: integer(2000), CacheWrite: integer(1000), Writes: map[string]*int64{"30m": integer(1000)}},
		}
		price := spend.Price{
			Status: "priced", CostUSD: text("0.01485"), KnownCostUSD: "0.01485", Currency: "USD",
			ListEstimate: true, CatalogRevision: "synthetic-catalog-v1", Mode: "historical",
			RateID: text("synthetic-rate"), RateSource: text("SYNTHETIC-only"), Tokens: &event.Tokens,
		}
		raw, _ := json.Marshal(event)
		p, _ := json.Marshal(price)
		if _, err := db.Exec(`INSERT INTO selected_requests(id,event) VALUES('EVT-30M',?)`, string(raw)); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO priced_requests(id,stamp,project,agent,model,price,contribution) VALUES('EVT-30M',0,'SYNTHETIC','pi','synthetic.model.v1',?,'{}')`, string(p)); err != nil {
			t.Fatal(err)
		}
	})

	inp, err := openInputs(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer inp.root.Close()
	est, err := export(inp, "copy.sqlite", s, "0000000000000000000000000000000000000000000000000000000000000000")
	if err != nil {
		t.Fatal(err)
	}
	r, _, sh, _, eh := fixtures(t)
	c, err := compare(r, s, sh, est, eh, "delivery-a.json", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Residuals.UnmatchedBilling) != 0 {
		t.Fatalf("unexpected unmatched billing for exported 30m cacheWrite TTL: %+v", c.Residuals.UnmatchedBilling)
	}
}
