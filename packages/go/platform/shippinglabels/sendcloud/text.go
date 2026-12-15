package sendcloud

import (
	"errors"
	"regexp"
	"strings"

	labels "tabcommerce.io/platform/shippinglabels"
)

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

const testLetter = "sendcloud:letter"

var sendcloudShipmentID = regexp.MustCompile("^[A-Za-z0-9_-]{1,128}$")
var errNoLocation = labels.ErrNoLocation
var errNoPoint = labels.ErrNoPoint
var errPointsUnavailable = errors.New("pickup points unavailable")
var clockTime = regexp.MustCompile("^(?:[01][0-9]|2[0-3]):[0-5][0-9]$|^24:00$")

func trimText(s string, max int) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > max {
		return string(r[:max])
	}
	return s
}

var _ labels.Provider = (*Client)(nil)
