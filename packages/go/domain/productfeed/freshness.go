// Package productfeed defines the product-feed lifecycle shared by API and Jobs.
package productfeed

import "time"

// MaxFileAge measures time since the platform last confirmed the published digest.
const MaxFileAge = 72 * time.Hour

func Fresh(confirmed, now time.Time) bool {
	age := now.Sub(confirmed)
	return age >= 0 && age <= MaxFileAge
}
