package backtest

import (
	"math/big"
	"regexp"
	"strconv"
	"strings"
)

var decimalPattern = regexp.MustCompile(`^[+-]?(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[eE]([+-]?[0-9]+))?$`)

func decimal(s string) (*big.Rat, error) {
	if len(s) > 128 {
		return nil, fail("bound-exceeded")
	}
	m := decimalPattern.FindStringSubmatch(s)
	if m == nil {
		return nil, fail("invalid-schema")
	}
	if m[1] != "" {
		n, e := strconv.Atoi(m[1])
		if e != nil || n > 18 || n < -18 {
			return nil, fail("bound-exceeded")
		}
	}
	r, ok := new(big.Rat).SetString(s)
	if !ok {
		return nil, fail("invalid-schema")
	}
	return r, nil
}
func money(r *big.Rat) string {
	// Every admitted decimal and multiplier has a terminating base-ten expansion.
	n := new(big.Int).Set(r.Denom())
	two, five := 0, 0
	for new(big.Int).Mod(n, big.NewInt(2)).Sign() == 0 {
		n.Div(n, big.NewInt(2))
		two++
	}
	for new(big.Int).Mod(n, big.NewInt(5)).Sign() == 0 {
		n.Div(n, big.NewInt(5))
		five++
	}
	s := r.FloatString(max(two, five))
	if strings.Contains(s, ".") {
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	}
	if s == "-0" {
		s = "0"
	}
	return s
}
func plus(a, b string) (string, error) {
	x, e := decimal(a)
	if e != nil {
		return "", e
	}
	y, e := decimal(b)
	if e != nil {
		return "", e
	}
	return money(x.Add(x, y)), nil
}
func difference(a, b string) *string {
	x, _ := decimal(a)
	y, _ := decimal(b)
	if x == nil || y == nil {
		return nil
	}
	return text(money(x.Sub(x, y)))
}
func ratio(delta, den string) *string {
	a, _ := decimal(delta)
	b, _ := decimal(den)
	if a == nil || b == nil || b.Sign() == 0 {
		return nil
	}
	a.Quo(a, b)
	a.Mul(a, big.NewRat(1000000, 1))
	sign := a.Sign()
	n := new(big.Int).Abs(a.Num())
	q, r := new(big.Int), new(big.Int)
	q.QuoRem(n, a.Denom(), r)
	twice := r.Mul(r, big.NewInt(2))
	cmp := twice.Cmp(a.Denom())
	if cmp > 0 || cmp == 0 && q.Bit(0) == 1 {
		q.Add(q, big.NewInt(1))
	}
	if sign < 0 {
		q.Neg(q)
	}
	return text(new(big.Rat).SetFrac(q, big.NewInt(1000000)).FloatString(6))
}
func text(s string) *string { return &s }
