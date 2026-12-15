package externalapps

import (
	"sync"
	"time"
)

// Both anonymous OAuth endpoints share this sliding window. Keeping only
// admitted starts bounds the entire history to 120 entries, even under churn.
type oauthWindow struct {
	sync.Mutex
	starts []oauthStart
}

type oauthStart struct {
	source  string
	expires time.Time
}

// OAuthRetryAfter charges a valid request or returns seconds until capacity.
func (s *Service) OAuthRetryAfter(source string) int {
	w := &s.oauth
	w.Lock()
	defer w.Unlock()
	now := s.now()
	for len(w.starts) > 0 && !now.Before(w.starts[0].expires) {
		w.starts = w.starts[1:]
	}
	var first time.Time
	count := 0
	for _, entry := range w.starts {
		if entry.source == source {
			if count == 0 {
				first = entry.expires
			}
			count++
		}
	}
	if count < 30 {
		if len(w.starts) < 120 {
			w.starts = append(w.starts, oauthStart{source, now.Add(time.Minute)})
			return 0
		}
		first = w.starts[0].expires
	}
	return max(1, int((first.Sub(now)+time.Second-1)/time.Second))
}
