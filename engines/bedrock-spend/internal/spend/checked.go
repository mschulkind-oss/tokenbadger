package spend

import (
	"encoding/json"
	"fmt"
	"math"
	"math/big"
)

func checkedAdd(a, b int64) (int64, error) {
	if (b > 0 && a > math.MaxInt64-b) || (b < 0 && a < math.MinInt64-b) {
		return 0, fmt.Errorf("token/count aggregate exceeds signed 64-bit range; narrow source scope or repair out-of-range usage (transaction rolled back)")
	}
	return a + b, nil
}
func tokenSum(t Tokens) (int64, error) {
	sum := int64(0)
	for _, p := range []*int64{t.Input, t.Output, t.CacheRead, t.CacheWrite} {
		var err error
		sum, err = checkedAdd(sum, val(p))
		if err != nil {
			return 0, err
		}
	}
	return sum, nil
}
func outOfRange(v any) bool {
	n, ok := v.(json.Number)
	if !ok {
		return false
	}
	i, ok := new(big.Int).SetString(string(n), 10)
	return ok && !i.IsInt64()
}
