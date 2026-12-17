package pricing

import (
	"math"
	"testing"
	"time"
)

func nearFloat(t *testing.T, got, want, tol float64, what string) {
	t.Helper()
	if math.IsNaN(got) || math.Abs(got-want) > tol {
		t.Fatalf("%s = %v, want %v (tol %v)", what, got, want, tol)
	}
}

func TestUnitPPIAnchorCollinearity(t *testing.T) {
	anchor := UnitPPIAnchor()
	if anchor.ModelKey != "unit-1x-5x-0.05x-1.25x" || anchor.ReferenceIndex != 1.0 {
		t.Fatalf("unexpected unit anchor: %+v", anchor)
	}
	shapes := []WorkloadShape{
		{Input: 1000, Output: 200, CacheRead: 9000, CacheWrite: 500},
		{Input: 50000, Output: 50000, CacheRead: 0, CacheWrite: 0},
		{Input: 100, Output: 10, CacheRead: 100000, CacheWrite: 1000},
	}
	for _, shape := range shapes {
		for _, scale := range []float64{0.5, 1.0, 2.0, 4.0} {
			ppi, err := ComputePPI(anchor.Rates.Scale(scale), shape, anchor)
			if err != nil {
				t.Fatalf("ComputePPI(scale=%v): %v", scale, err)
			}
			nearFloat(t, ppi, scale, 1e-12, "collinear model PPI equals list input price")
		}
	}
}

func TestResolveAnchor(t *testing.T) {
	cat, err := DefaultUnifiedCatalog()
	if err != nil {
		t.Fatalf("DefaultUnifiedCatalog: %v", err)
	}
	at := time.Date(2026, 11, 18, 0, 0, 0, 0, time.UTC)
	a, err := cat.ResolveAnchor("openai.gpt-6.1-sol", &at)
	if err != nil {
		t.Fatalf("ResolveAnchor known model: %v", err)
	}
	nearFloat(t, a.ReferenceIndex, 2.0, 1e-12, "sol anchor reference index")
	if _, err := cat.ResolveAnchor("does-not-exist-model", &at); err == nil {
		t.Fatal("expected error for unknown anchor model")
	}
}
