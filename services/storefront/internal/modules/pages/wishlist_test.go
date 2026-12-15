package pages

import (
	"fmt"
	"strings"
	"testing"
)

func TestGuestWishlistIDs(t *testing.T) {
	many := make([]string, 0, 130)
	for i := 1; i <= 130; i++ {
		many = append(many, fmt.Sprint(i))
	}
	for _, tc := range []struct {
		in   string
		want string
	}{
		{"", "[]"},
		{"12,34", "[12 34]"},
		{"34,12,34", "[34 12]"},
		{"12,x,-3,0,,7.5,99999999999999999999999,56", "[12 56]"},
		{" 12 , 34 ", "[]"},
		{strings.Join(many, ","), fmt.Sprint(wishlistRange(1, 50))},
	} {
		if got := fmt.Sprint(guestWishlistIDs(tc.in)); got != tc.want {
			t.Errorf("guestWishlistIDs(%.40q) = %s, want %s", tc.in, got, tc.want)
		}
	}
}

func wishlistRange(from, to int64) []int64 {
	var out []int64
	for i := from; i <= to; i++ {
		out = append(out, i)
	}
	return out
}
