package backtest

import (
	"testing"
	"time"
)

func TestCUR2UTCBoundariesAndMalformed(t *testing.T) {
	for _, tc := range []struct{ name, start, end, state, reason string }{{"offset", "2026-09-30T20:00:00-04:00", "2026-10-01T20:00:00-04:00", "observed", ""}, {"outside", "2026-10-02T00:00:00Z", "2026-10-03T00:00:00Z", "no-observed-row", ""}, {"cross", "2026-10-01T23:00:00Z", "2026-10-02T01:00:00Z", "no-observed-row", "interval-unsupported"}, {"undated", "", "", "no-observed-row", "interval-unsupported"}, {"naive", "2026-10-01T00:00:00", "2026-10-02T00:00:00Z", "error", ""}} {
		t.Run(tc.name, func(t *testing.T) {
			r, s, sh, e, eh := fixtures(t)
			editCSV(t, r, func(rows [][]string) [][]string {
				for _, row := range rows[1:] {
					row[2] = tc.start
					row[3] = tc.end
				}
				return rows
			})
			c, err := compare(r, s, sh, e, eh, "delivery-a.json", "")
			if tc.state == "error" {
				if err == nil {
					t.Fatal("admitted")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if c.BillingState != tc.state {
				t.Fatal(c.BillingState)
			}
			if tc.reason != "" && (len(c.Residuals.UnmatchedBilling) != 1 || c.Residuals.UnmatchedBilling[0].Reason != tc.reason) {
				t.Fatal(c.Residuals)
			}
		})
	}
	for _, s := range []string{"2026-03-08T01:30:00-05:00", "2026-03-08T03:30:00-04:00", "2026-11-01T01:30:00-04:00", "2026-11-01T01:30:00-05:00", "2028-02-29T23:59:59Z"} {
		v, e := timeParse(s)
		if e != nil || v.Location() != time.UTC {
			t.Fatal(v, e)
		}
	}
	if _, _, e := (interval{"2028-02-29T00:00:00Z", "2028-03-01T00:00:00Z"}).times(); e != nil {
		t.Fatal(e)
	}
	if _, _, e := (interval{"2026-10-31T00:00:00Z", "2026-11-02T00:00:00Z"}).times(); e == nil {
		t.Fatal("month")
	}
}
func TestCUR2WrongHeaderAndFractionalToken(t *testing.T) {
	for _, bad := range []string{"header", "fractional", "nan", "period", "product"} {
		t.Run(bad, func(t *testing.T) {
			r, s, sh, e, eh := fixtures(t)
			editCSV(t, r, func(rows [][]string) [][]string {
				switch bad {
				case "header":
					rows[0][0] = "wrong"
				case "fractional":
					rows[1][8] = "0.000001"
				case "nan":
					rows[1][11] = "NaN"
				case "period":
					rows[1][0] = "2026-09-01T00:00:00Z"
				case "product":
					rows[1][16] = `{"a":1,"a":2}`
				}
				return rows
			})
			if _, err := compare(r, s, sh, e, eh, "delivery-a.json", ""); err == nil {
				t.Fatal("admitted")
			}
		})
	}
}

func TestCUR2QuotedMultilineReorderedHeader(t *testing.T) {
	r, s, sh, e, eh := fixtures(t)
	editCSV(t, r, func(rows [][]string) [][]string {
		for _, row := range rows[1:] {
			row[16] = "{\n\"synthetic\":\"comma,quoted\"\n}"
		}
		for _, row := range rows {
			row[0], row[1] = row[1], row[0]
		}
		return rows
	})
	c, err := compare(r, s, sh, e, eh, "delivery-a.json", "")
	if err != nil || c.Cohorts[0].Unblended.BilledKnown != "0.01485" {
		t.Fatal(err)
	}
}
