package merchantfeed

import "regexp"

var tagPattern = regexp.MustCompile(`^GTM-[A-Z0-9]{4,20}$`)

// ValidContainer reports whether id is a Google Tag Manager web container ID.
func ValidContainer(id string) bool { return tagPattern.MatchString(id) }
