package bootstrap

import "net/http"

type fxHTTPTransport func(*http.Request) (*http.Response, error)

func (f fxHTTPTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
