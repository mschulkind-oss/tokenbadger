package usage

import (
	"context"
	"math/big"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRepairExactDecimalAmounts(t *testing.T) {
	a := newAggregate()
	a.cost, _ = new(big.Rat).SetString("0.00000000000000000001")
	_, p := a.result()
	if p.KnownCostUSD != "0.00000000000000000001" {
		t.Fatal("catalog rounded", p.KnownCostUSD)
	}
	var c clientAccumulator
	s := "0." + strings.Repeat("0", 140) + "1"
	c.add(&s)
	if c.result().KnownUSD != s {
		t.Fatal("client rounded", c.result())
	}
}
func TestRepairActualPiCompactionClientCostsDisjoint(t *testing.T) {
	path, roots := workspace(t)
	header := map[string]any{"type": "session", "version": 3, "id": "session", "cwd": path}
	message := map[string]any{"type": "message", "id": "response", "timestamp": "2026-10-08T12:00:00Z", "message": map[string]any{"role": "assistant", "provider": "amazon-bedrock", "model": "global.openai.gpt-6.1-sol", "usage": map[string]any{"input": 2, "output": 1, "cacheRead": 0, "cacheWrite": 0, "cost": map[string]any{"total": 0.125}}}}
	compact := map[string]any{"type": "compaction", "id": "compact", "timestamp": "2026-10-08T12:00:00Z", "usage": map[string]any{"input": 1, "output": 2, "cacheRead": 0, "cacheWrite": 0, "cost": map[string]any{"total": 0.25}}}
	writeRows(t, filepath.Join(path, ".yolo/home/pi/agent/sessions/a.jsonl"), header, message, compact)
	o := Options{Database: filepath.Join(t.TempDir(), "owned", "usage.sqlite"), Now: func() time.Time { return time.Date(2026, 10, 8, 15, 0, 0, 0, time.UTC) }}
	if _, e := Refresh(context.Background(), roots, o); e != nil {
		t.Fatal(e)
	}
	s, _, e := ReadReport(context.Background(), roots, o)
	if e != nil {
		t.Fatal(e)
	}
	w := s.Windows.Today
	if w.Observed.Events != 1 || *w.Observed.Tokens.Input != 2 || w.IndependentEvidence.Operations != 1 || *w.IndependentEvidence.Tokens.Input != 1 || w.ClientCost.KnownUSD != "0.375" || w.ClientCost.Records != 2 || w.ClientCost.Missing != 0 {
		t.Fatal(w)
	}
	if len(w.ByAgent) != 1 || w.ByAgent[0].ClientCost.KnownUSD != "0.125" {
		t.Fatal("selected group amount duplicated", w.ByAgent)
	}
	if w.Pricing.KnownCostUSD == "0.375" {
		t.Fatal("client estimate became catalog price")
	}
}
