package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSetupChallenge(t *testing.T) {
	s := &ipChallenge{}
	for _, tc := range []struct {
		path, body string
		status     int
	}{
		{"/", "", 404}, {"/.well-known/acme-challenge/bad", "", 404},
		{"/.well-known/acme-challenge/valid", "proof", 200},
	} {
		s.set("/.well-known/acme-challenge/valid", "proof")
		w := httptest.NewRecorder()
		s.ServeHTTP(w, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if w.Code != tc.status || tc.status == 200 && w.Body.String() != tc.body {
			t.Fatalf("%s: %v", tc.path, w)
		}
	}
	s.set("", "")
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest("GET", "/.well-known/acme-challenge/valid", nil))
	if w.Code != 404 {
		t.Fatal("expired challenge still serves")
	}
}
