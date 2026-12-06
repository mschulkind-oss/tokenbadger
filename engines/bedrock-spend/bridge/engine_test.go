package bridge

import (
	"context"
	"testing"
)

func TestBridgeOpensExistingEngineAndKeepsCatalogIndependent(t *testing.T) {
	ctx := context.Background()
	engine, err := Open(ctx, ":memory:", Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	if _, err := engine.Update(ctx, SourceConfig{}, false); err != nil {
		t.Fatal(err)
	}
	report, err := engine.Report(ctx, ReportQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if report.MonthToDate.Events != 0 || report.MonthToDate.KnownCostUSD != "0" {
		t.Fatalf("empty report: %+v", report.MonthToDate)
	}
	first, second := Catalog(), Catalog()
	if len(first) == 0 || len(second) == 0 {
		t.Fatal("missing shared catalog")
	}
	original := second[0]
	first[0] ^= 1
	if second[0] != original || Catalog()[0] != original {
		t.Fatal("catalog copy aliases shared source")
	}
}
