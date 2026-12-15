package externalapps

import (
	"crypto/ed25519"
	"errors"
	"net/http"
	"testing"
)

type countTrips int

func (n *countTrips) RoundTrip(*http.Request) (*http.Response, error) {
	*n++
	return nil, errors.New("sent")
}

// The operator sets the directory's address (external-apps.md §10). Only a plain HTTPS address is asked.
func TestReviewDirectoryIsAskedOnlyOverHTTPS(t *testing.T) {
	var sent countTrips
	for _, address := range []string{"http://example.com/directory", "https://user:secret@example.com/directory", "https://example.com/directory#x", "https:///directory", "file:///etc/passwd", "", ":"} {
		d := directoryCache{url: address, client: &http.Client{Transport: &sent}}
		if d.fetch(t.Context()) != nil || sent != 0 {
			t.Fatalf("%q was asked", address)
		}
	}
	d := directoryCache{url: "https://example.com/directory", client: &http.Client{Transport: &sent}}
	if d.fetch(t.Context()); sent != 1 {
		t.Fatal("the HTTPS address was not asked")
	}
}

// Every page that may refresh the directory does it with no connection taken: a slow directory host must not hold
// the store's database (T24).
func TestReviewDirectoryIsFetchedWithoutAConnection(t *testing.T) {
	for name, open := range map[string]func(fixture) error{
		"browse":  func(f fixture) error { _, err := f.BrowseDirectory(t.Context(), f.owner); return err },
		"list":    func(f fixture) error { _, err := f.List(t.Context(), f.owner, f.owner); return err },
		"consent": func(f fixture) error { _, err := f.Preview(t.Context(), f.owner, f.request); return err },
	} {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			asked := 0
			f.WithDirectory("https://example.com/directory")
			f.directory.keys = map[string]ed25519.PublicKey{"test": make([]byte, ed25519.PublicKeySize)}
			f.directory.client = &http.Client{Transport: tripFunc(func(*http.Request) (*http.Response, error) {
				asked++
				if n := f.db.Stat().AcquiredConns(); n != 0 {
					t.Errorf("%d connections held", n)
				}
				return nil, errors.New("slow")
			})}
			if err := open(f); err != nil || asked != 1 {
				t.Fatalf("asked %d times: %v", asked, err)
			}
		})
	}
}

type tripFunc func(*http.Request) (*http.Response, error)

func (f tripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
