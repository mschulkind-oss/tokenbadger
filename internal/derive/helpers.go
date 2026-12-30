package derive

import (
	"encoding/json"
	"math"
	"sort"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
)

// quantile is the nearest-rank p-quantile: the smallest value at or above
// rank ceil(p*n). The input is copied so caller order is preserved.
func quantile(values []float64, p float64) *float64 {
	if len(values) == 0 {
		return nil
	}
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	rank := int(math.Ceil(p * float64(len(sorted))))
	if rank < 1 {
		rank = 1
	}
	if rank > len(sorted) {
		rank = len(sorted)
	}
	v := sorted[rank-1]
	return &v
}

// promptCounts recovers total prompt context and cache-read share from
// transcript/SDK token shapes: uncached input plus cache parts recovers
// total prompt context; the SDK openai-completions convention (cache
// excluded from input) is handled by the same sum.
func promptCounts(t local.Tokens) (*float64, *float64) {
	var p float64
	if t.Input.Value != nil && t.CacheRead.Value != nil && t.CacheWrite.Value != nil {
		p = float64(*t.Input.Value) + float64(*t.CacheRead.Value) + float64(*t.CacheWrite.Value)
	} else if t.Total.Value != nil && t.Output.Value != nil && *t.Total.Value >= *t.Output.Value {
		// Verified SDK normalized total includes uncached input, output, cache read
		// and write (reasoning is a subset of output). This recovers total context,
		// not the unknown individual zero counters.
		p = float64(*t.Total.Value - *t.Output.Value)
	} else {
		return nil, nil
	}
	if t.CacheRead.Value == nil {
		return &p, nil
	}
	if p <= 0 {
		return &p, nil
	}
	c := float64(*t.CacheRead.Value) / p
	return &p, &c
}

func numPtr(n *int64) *float64 {
	if n == nil {
		return nil
	}
	v := float64(*n)
	return &v
}

// record normalizes nested core-evidence maps arriving either directly or via JSON.
func record(v any) map[string]any {
	if v == nil {
		return nil
	}
	switch m := v.(type) {
	case map[string]any:
		return m
	case local.CoreRecord:
		return map[string]any(m)
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return nil
	}
	return m
}

func label(m map[string]any, k string) string {
	s, _ := m[k].(string)
	return s
}

func numeric(m map[string]any, k string) *float64 {
	n, ok := m[k].(float64)
	if !ok {
		return nil
	}
	return &n
}
