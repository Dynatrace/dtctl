package format

import "math/big"

// ExactDecimal writes r, a value read from a decimal literal, as a JSON number
// with as many fraction digits as it needs and no more: one spelling per
// value, so 0.1, 0.10 and 1e-1 all come out as 0.1. A value no decimal
// literal yields (1/3) is rounded; callers pass only decimal values.
func ExactDecimal(r *big.Rat) string {
	if r.IsInt() {
		return r.Num().String()
	}
	// A decimal literal's denominator is 2^a·5^b; it needs max(a, b) digits.
	d := new(big.Int).Set(r.Denom())
	digits := 0
	two, five, zero := big.NewInt(2), big.NewInt(5), new(big.Int)
	for m := new(big.Int); ; digits++ {
		m.Mod(d, two)
		if m.Cmp(zero) != 0 {
			break
		}
		d.Quo(d, two)
	}
	fives := 0
	for m := new(big.Int); ; fives++ {
		m.Mod(d, five)
		if m.Cmp(zero) != 0 {
			break
		}
		d.Quo(d, five)
	}
	if fives > digits {
		digits = fives
	}
	return r.FloatString(digits)
}
