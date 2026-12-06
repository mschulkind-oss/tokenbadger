package spend

import (
	"fmt"
	"math/big"
	"strings"
)

// decimal uses arbitrary precision rational arithmetic; catalog validation permits
// only finite decimal rates and a power-of-ten token denominator.
func decimal(s string) (*big.Rat, error) {
	if s == "" {
		return nil, fmt.Errorf("empty decimal")
	}
	for i, c := range s {
		if (c < '0' || c > '9') && c != '.' && !(i == 0 && c == '-') {
			return nil, fmt.Errorf("invalid decimal")
		}
	}
	r, ok := new(big.Rat).SetString(s)
	if !ok {
		return nil, fmt.Errorf("invalid decimal")
	}
	return r, nil
}
func mustDecimal(s string) *big.Rat {
	r, err := decimal(s)
	if err != nil {
		panic(err)
	}
	return r
}
func money(r *big.Rat) string {
	if r.IsInt() {
		return r.Num().String()
	}
	d := new(big.Int).Set(r.Denom())
	two, five := big.NewInt(2), big.NewInt(5)
	n2, n5 := 0, 0
	rem := new(big.Int)
	for {
		rem.Mod(d, two)
		if rem.Sign() != 0 {
			break
		}
		d.Div(d, two)
		n2++
	}
	for {
		rem.Mod(d, five)
		if rem.Sign() != 0 {
			break
		}
		d.Div(d, five)
		n5++
	}
	if d.Cmp(big.NewInt(1)) != 0 {
		panic("non-terminating money")
	}
	scale := max(n2, n5)
	return strings.TrimRight(strings.TrimRight(r.FloatString(scale), "0"), ".")
}
func moneyString(r *big.Rat) string {
	if r.IsInt() {
		return r.Num().String()
	}
	return money(r)
}
func addMoney(a, b string, sign int64) string {
	r := mustDecimal(a)
	v := mustDecimal(b)
	if sign < 0 {
		v.Neg(v)
	}
	return moneyString(r.Add(r, v))
}
