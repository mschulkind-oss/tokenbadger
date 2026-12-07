package pricing

import (
	"math"
	"testing"
)

func nearFloat(t *testing.T, got, want, tol float64, what string) {
	t.Helper()
	if math.IsNaN(got) || math.Abs(got-want) > tol {
		t.Fatalf("%s = %v, want %v (tol %v)", what, got, want, tol)
	}
}

func TestMPIAnchorInvariant(t *testing.T) {
	anchor := DefaultMPIAnchor()
	for name, shape := range map[string]WorkloadShape{
		"corpus":    DefaultCorpusShape(),
		"workhorse": DefaultWorkhorseShape(),
	} {
		mpi, err := ComputeMPI(anchor.Rates, shape, anchor)
		if err != nil {
			t.Fatalf("%s: ComputeMPI(anchor): %v", name, err)
		}
		nearFloat(t, mpi, 2.0, 1e-12, name+" anchor MPI")

		// Terra (0.5x all rates) must be 1.0, Opus 5.5 (2x all rates) must be 4.0.
		terraMPI, err := ComputeMPI(anchor.Rates.Scale(0.5), shape, anchor)
		if err != nil {
			t.Fatalf("%s: terra: %v", name, err)
		}
		nearFloat(t, terraMPI, 1.0, 1e-12, name+" terra MPI")

		opusMPI, err := ComputeMPI(anchor.Rates.Scale(2.0), shape, anchor)
		if err != nil {
			t.Fatalf("%s: opus: %v", name, err)
		}
		nearFloat(t, opusMPI, 4.0, 1e-12, name+" opus MPI")
	}
}

func TestMPIShapeParityWithDocs(t *testing.T) {
	anchor := DefaultMPIAnchor()
	corpus := DefaultCorpusShape()

	// docs/research/pricing-index-subscription.md: Sol 6.1 = $9,993.94125 (MPI 2.00)
	nearFloat(t, anchor.Rates.CostForShape(corpus), 9993.94125, 1e-6, "sol corpus cost")

	// Argon 4 (no cache write premium -> CacheWritePerM nil -> falls back to InputPerM)
	argon := TokenRates{InputPerM: 2.0, OutputPerM: 10.0, CacheReadPerM: 0.1}
	nearFloat(t, argon.CostForShape(corpus), 9112.121643, 1e-6, "argon corpus cost")
	argonMPI, err := ComputeMPI(argon, corpus, anchor)
	if err != nil {
		t.Fatalf("argon MPI: %v", err)
	}
	nearFloat(t, argonMPI, 1.823529, 1e-5, "argon corpus MPI")

	// Explicit 0.0 cache write (e.g. implicit prefix caching) is preserved, not coalesced to InputPerM.
	zeroCW := 0.0
	argonZeroCW := TokenRates{InputPerM: 2.0, OutputPerM: 10.0, CacheReadPerM: 0.1, CacheWritePerM: &zeroCW}
	nearFloat(t, argonZeroCW.CostForShape(corpus), 5584.843215, 1e-6, "zero cw corpus cost")

	// docs/reference/personal-pricing-index.md §2: 2026-11-13 workhorse shape -> Sol 6.1 OR = $0.20451/Mtok
	workhorse := DefaultWorkhorseShape()
	effPerM, err := anchor.Rates.EffectivePerM(workhorse)
	if err != nil {
		t.Fatalf("workhorse EffectivePerM: %v", err)
	}
	nearFloat(t, effPerM, 0.20451, 1e-4, "workhorse Sol 6.1 effective $/Mtok")
}

func TestMPINullAndInvalidInputs(t *testing.T) {
	anchor := DefaultMPIAnchor()

	if _, err := anchor.Rates.EffectivePerM(WorkloadShape{}); err == nil {
		t.Fatal("empty shape EffectivePerM should fail")
	}
	if _, err := ComputeMPI(anchor.Rates, WorkloadShape{}, anchor); err == nil {
		t.Fatal("empty shape ComputeMPI should fail")
	}
	if _, err := ComputeMPI(anchor.Rates, DefaultCorpusShape(), MPIAnchor{ReferenceIndex: 2.0}); err == nil {
		t.Fatal("zero-cost anchor ComputeMPI should fail")
	}
	if _, err := ComputeMPI(anchor.Rates, DefaultCorpusShape(), MPIAnchor{ReferenceIndex: 0, Rates: anchor.Rates}); err == nil {
		t.Fatal("zero reference index ComputeMPI should fail")
	}
}

func TestCardToTokenRatesParity(t *testing.T) {
	sl, err := ResolveCard("streamlake-floor@2026-10-21")
	if err != nil {
		t.Fatalf("ResolveCard(streamlake): %v", err)
	}
	kilo, err := ResolveCard("kilo@2026-10-21")
	if err != nil {
		t.Fatalf("ResolveCard(kilo): %v", err)
	}

	shape := DefaultWorkhorseShape()
	anchor := DefaultMPIAnchor()

	slRates := sl.ToTokenRates()
	kiloRates := kilo.ToTokenRates()
	nearFloat(t, slRates.InputPerM, sl.InputPerM, 1e-12, "streamlake input")
	nearFloat(t, slRates.OutputPerM, sl.OutputPerM, 1e-12, "streamlake output")
	nearFloat(t, slRates.CacheReadPerM, sl.CacheReadPerM, 1e-12, "streamlake cache_read")

	slEff, err := slRates.EffectivePerM(shape)
	if err != nil {
		t.Fatalf("sl EffectivePerM: %v", err)
	}
	kiloEff, err := kiloRates.EffectivePerM(shape)
	if err != nil {
		t.Fatalf("kilo EffectivePerM: %v", err)
	}
	nearFloat(t, kiloEff, 2*slEff, 1e-12, "kilo is 2x streamlake")

	slMPI, err := ComputeMPI(slRates, shape, anchor)
	if err != nil {
		t.Fatalf("sl MPI: %v", err)
	}
	kiloMPI, err := ComputeMPI(kiloRates, shape, anchor)
	if err != nil {
		t.Fatalf("kilo MPI: %v", err)
	}
	nearFloat(t, kiloMPI, 2*slMPI, 1e-12, "kilo MPI is 2x streamlake MPI")
}
