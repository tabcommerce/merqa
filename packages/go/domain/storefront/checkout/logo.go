package checkout

import "math"

// Logo is an image for the checkout-family header and its display box in
// pixels. Height is 0 when the image's size is unknown (the stylesheet bounds it).
type Logo struct {
	Src           string
	Width, Height int
}

// The checkout-family header bounds its logo on both sides, whatever the
// requested width and the image's shape.
const (
	LogoMaxWidth  = 240
	LogoMaxHeight = 44
)

// FitLogo is the display box for an image of natW x natH shown at width: no
// wider than LogoMaxWidth, no taller than LogoMaxHeight, aspect kept. The
// Storefront and `merqa theme dev` size the header logo the same way.
func FitLogo(src string, width, natW, natH int) *Logo {
	w := float64(min(width, LogoMaxWidth))
	if natW <= 0 || natH <= 0 {
		return &Logo{Src: src, Width: int(w)}
	}
	h := w * float64(natH) / float64(natW)
	if h > LogoMaxHeight {
		h, w = LogoMaxHeight, LogoMaxHeight*float64(natW)/float64(natH)
	}
	return &Logo{Src: src, Width: max(1, int(math.Round(w))), Height: max(1, int(math.Round(h)))}
}
