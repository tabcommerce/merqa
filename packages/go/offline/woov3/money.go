package woov3

import (
	"fmt"
	"strconv"
	"strings"
)

// MinorUnits converts unsigned Woo order totals, line totals or prices for
// import. The source currency supplies the exponent. Extra zeroes are exact.
func MinorUnits(amount string, exponent int) (int64, error) {
	whole, frac, dot := strings.Cut(amount, ".")
	if exponent < 0 || exponent > 18 || whole == "" || (dot && frac == "") {
		return 0, fmt.Errorf("invalid decimal amount or exponent")
	}
	for _, digits := range []string{whole, frac} {
		for _, r := range digits {
			if r < '0' || r > '9' {
				return 0, fmt.Errorf("invalid decimal digit")
			}
		}
	}
	frac = strings.TrimRight(frac, "0")
	if len(frac) > exponent {
		return 0, fmt.Errorf("amount exceeds currency precision")
	}
	return strconv.ParseInt(whole+frac+strings.Repeat("0", exponent-len(frac)), 10, 64)
}
