package aggregate

import (
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
)

func TestEndpointHealthQueueStallsAndDecodeDegradation(t *testing.T) {
	base := time.Date(2026, 10, 11, 12, 0, 0, 0, time.UTC)
	var obs []local.Observation

	// 5 shallow-context (<10k) tokstats rows on deepinfra: fast ~100 tok/s, low TTFT.
	for i := 0; i < 5; i++ {
		in := int64(2_000)
		out := int64(500)
		cw := int64(0)
		cr := int64(0)
		e2e := int64(5_500)
		ttft := 500.0
		obs = append(obs, local.Observation{
			IdentityKey: "shallow-" + string(rune('a'+i)),
			Disposition: "included",
			Grain:       "tokstats",
			Provider:    "deepinfra",
			Model:       "deepseek-v3.1",
			Time:        base.Add(time.Duration(i) * time.Minute),
			Tokens: local.Tokens{
				Input:      local.Token{Value: &in},
				Output:     local.Token{Value: &out},
				CacheRead:  local.Token{Value: &cr},
				CacheWrite: local.Token{Value: &cw},
			},
			TokStats: &local.TokStats{E2EMS: &e2e, FirstDeltaMS: &ttft},
		})
	}

	// 5 deep-context (100-200k) tokstats rows on deepinfra: collapsed ~25 tok/s, normal TTFT.
	for i := 0; i < 5; i++ {
		in := int64(150_000)
		out := int64(500)
		cw := int64(0)
		cr := int64(0)
		e2e := int64(20_500)
		ttft := 500.0
		obs = append(obs, local.Observation{
			IdentityKey: "deep-" + string(rune('a'+i)),
			Disposition: "included",
			Grain:       "tokstats",
			Provider:    "deepinfra",
			Model:       "deepseek-v3.1",
			Time:        base.Add(time.Duration(10+i) * time.Minute),
			Tokens: local.Tokens{
				Input:      local.Token{Value: &in},
				Output:     local.Token{Value: &out},
				CacheRead:  local.Token{Value: &cr},
				CacheWrite: local.Token{Value: &cw},
			},
			TokStats: &local.TokStats{E2EMS: &e2e, FirstDeltaMS: &ttft},
		})
	}

	// 5 tokstats rows on cloudflare: queue stalled (TTFT = 125s > 60s).
	for i := 0; i < 5; i++ {
		in := int64(2_000)
		out := int64(500)
		cw := int64(0)
		cr := int64(0)
		e2e := int64(130_000)
		ttft := 125_000.0
		obs = append(obs, local.Observation{
			IdentityKey: "cf-" + string(rune('a'+i)),
			Disposition: "included",
			Grain:       "tokstats",
			Provider:    "cloudflare",
			Model:       "deepseek-v3.1",
			Time:        base.Add(time.Duration(20+i) * time.Minute),
			Tokens: local.Tokens{
				Input:      local.Token{Value: &in},
				Output:     local.Token{Value: &out},
				CacheRead:  local.Token{Value: &cr},
				CacheWrite: local.Token{Value: &cw},
			},
			TokStats: &local.TokStats{E2EMS: &e2e, FirstDeltaMS: &ttft},
		})
	}

	// An SDK observation on a different grain must NOT be pooled into tokstats.
	sdkTTFT := 90_000.0
	sdkDone := 95_000.0
	res := local.Result{
		Observations: obs,
		SDKObservations: []local.SDKObservation{{
			Key:            "sdk-1",
			Provider:       "cloudflare",
			Model:          "deepseek-v3.1",
			Outcome:        "success",
			Time:           base.Add(30 * time.Minute),
			FirstContentMS: &sdkTTFT,
			CompletedMS:    &sdkDone,
		}},
	}

	got := EndpointHealth(res, SpeedFilter{}, SpeedGrainTokstats)
	if got.Grain != SpeedGrainTokstats {
		t.Fatalf("grain = %q, want tokstats", got.Grain)
	}
	if len(got.Rows) != 2 {
		t.Fatalf("rows = %d (%+v), want 2 (cloudflare, deepinfra)", len(got.Rows), got.Rows)
	}

	cf := got.Rows[0]
	if cf.Provider != "cloudflare" || cf.QueueStallCount != 5 {
		t.Fatalf("cloudflare row = %+v, want 5 queue stalls (sdk row excluded)", cf)
	}
	if cf.TTFTP50MS == nil || *cf.TTFTP50MS != 125_000.0 {
		t.Fatalf("cloudflare TTFTP50MS = %v, want 125000", cf.TTFTP50MS)
	}

	di := got.Rows[1]
	if di.Provider != "deepinfra" || !di.DecodeDegraded {
		t.Fatalf("deepinfra row = %+v, want DecodeDegraded=true", di)
	}
	if di.DeepContextBin != "100-200k" || di.DecodeRatio == nil || *di.DecodeRatio > 0.5 {
		t.Fatalf("deepinfra ratio = %v bin = %q, want <= 0.5 at 100-200k", di.DecodeRatio, di.DeepContextBin)
	}

	upstream := EndpointHealth(res, SpeedFilter{}, SpeedGrainUpstream)
	if upstream.Status != "not_available_for_grain" {
		t.Fatalf("or-upstream status = %q, want not_available_for_grain", upstream.Status)
	}
}
