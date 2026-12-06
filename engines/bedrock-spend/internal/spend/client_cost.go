package spend

import (
	"encoding/json"
	"math/big"
	"regexp"
	"strconv"
	"strings"
)

var clientDecimal = regexp.MustCompile(`^[+]?[0-9]+(?:\.[0-9]+)?(?:[eE][+-]?[0-9]{1,4})?$`)

func clientCost(v any) *string {
	n, ok := v.(json.Number)
	if !ok {
		return nil
	}
	s := string(n)
	if len(s) > 128 || !clientDecimal.MatchString(s) {
		return nil
	}
	if i := strings.IndexAny(s, "eE"); i >= 0 {
		exponent, err := strconv.Atoi(s[i+1:])
		if err != nil || exponent < -4096 || exponent > 308 {
			return nil
		}
	}
	r, ok := new(big.Rat).SetString(s)
	if !ok || r.Sign() < 0 {
		return nil
	}
	result := moneyString(r)
	return &result
}
