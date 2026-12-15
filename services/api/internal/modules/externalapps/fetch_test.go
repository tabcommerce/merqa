package externalapps

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"tabcommerce.io/platform/externalapp"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/publichttp"
)

const clientID = "https://example.com/client"

func body(id string) string {
	return fmt.Sprintf(`{"client_id":%q,"client_name":"Demo","scope":"orders.read","redirect_uris":["https://example.com/cb"],"merqa":{"manifest_version":1}}`, id)
}

func respond(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	fmt.Fprint(w, body("https://example.com"+r.URL.Path))
}

func probe(t *testing.T, handler http.HandlerFunc) (*Fetcher, *atomic.Int32) {
	t.Helper()
	srv := httptest.NewTLSServer(handler)
	t.Cleanup(srv.Close)
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	calls := new(atomic.Int32)
	f := NewFetcher()
	f.client = publichttp.NewProbe(publichttp.ProbeOptions{
		RootCAs: roots,
		Lookup: func(context.Context, string) ([]net.IPAddr, error) {
			if calls.Add(1)%2 == 0 {
				return []net.IPAddr{{IP: net.IPv4(127, 0, 0, 1)}}, nil
			}
			return []net.IPAddr{{IP: net.ParseIP("1.1.1.1")}}, nil
		},
		Dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if addr != "1.1.1.1:443" {
				t.Errorf("unpinned dial %s", addr)
				return nil, publichttp.ErrUnsafe
			}
			return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
		},
	})
	return f, calls
}

func TestFetchRefusesNonPublicDestinations(t *testing.T) {
	for _, ip := range []string{"127.0.0.1", "::1", "10.1.2.3", "172.16.0.1", "192.168.1.1", "100.64.1.1", "169.254.169.254", "168.63.129.16", "0.0.0.0", "224.0.0.1", "192.0.2.1", "::ffff:127.0.0.1", "fc00::1", "fe80::1", "2001:db8::1", "64:ff9b::a00:1", "8.8.8.8"} {
		f := NewFetcher()
		f.client = publichttp.NewProbe(publichttp.ProbeOptions{
			Lookup: func(context.Context, string) ([]net.IPAddr, error) {
				return []net.IPAddr{{IP: net.ParseIP("1.1.1.1")}, {IP: net.ParseIP(ip)}}, nil
			},
			LocalAddrs: func() ([]net.Addr, error) { return []net.Addr{&net.IPNet{IP: net.ParseIP("8.8.8.8")}}, nil },
			Dial: func(context.Context, string, string) (net.Conn, error) {
				t.Errorf("dial for mixed answer with %s", ip)
				return nil, publichttp.ErrUnsafe
			},
		})
		if _, err := f.Fetch(t.Context(), clientID); !errors.Is(err, publichttp.ErrUnsafe) {
			t.Errorf("accepted %s: %v", ip, err)
		}
	}
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	f, calls := probe(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Host != "example.com" || r.TLS.ServerName != "example.com" || r.Header.Get("Accept") != "application/json" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Errorf("unexpected request %v", r.Header)
		}
		respond(w, r)
	})
	if _, err := f.Fetch(t.Context(), clientID); err != nil || calls.Load() != 1 {
		t.Fatalf("first resolution: %v, %d", err, calls.Load())
	}
	if _, err := f.Fetch(t.Context(), clientID+"2"); !errors.Is(err, publichttp.ErrUnsafe) || calls.Load() != 2 {
		t.Fatalf("DNS rebind: %v", err)
	}
}

func TestFetchDoesNotFollowRedirects(t *testing.T) {
	for _, target := range []string{"/next", "https://127.0.0.1/private", "https://other.example.org/path"} {
		f, calls := probe(t, func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, target, 302) })
		if _, err := f.Fetch(t.Context(), clientID); err == nil || calls.Load() != 1 {
			t.Errorf("redirect %s: %v", target, err)
		}
	}
}

func TestFetchBounds(t *testing.T) {
	for _, tc := range []struct {
		status int
		mime   string
		size   int
		ok     bool
	}{
		{200, "application/json", 32768, true}, {200, "application/json", 32769, false}, {404, "application/json", 0, false}, {200, "text/html", 0, false}, {200, "application/jsonp", 0, false},
	} {
		f, _ := probe(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", tc.mime)
			w.WriteHeader(tc.status)
			data := body(clientID)
			fmt.Fprint(w, data+strings.Repeat(" ", max(0, tc.size-len(data))))
		})
		if _, err := f.Fetch(t.Context(), clientID); (err == nil) != tc.ok {
			t.Errorf("%+v: %v", tc, err)
		}
	}
	f, _ := probe(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	started := time.Now()
	if _, err := f.Fetch(t.Context(), clientID); !errors.Is(err, context.DeadlineExceeded) || time.Since(started) > 7*time.Second {
		t.Fatalf("deadline: %v", err)
	}
}

func TestFetchRateLimitAndCache(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, strings.Replace(body("http://"+r.Host+r.URL.Path), "https://example.com/cb", "https://127.0.0.1/cb", 1))
	}))
	defer server.Close()
	t.Setenv("APP_ENV", "production")
	if _, err := NewFetcher().Fetch(t.Context(), server.URL+"/client"); err == nil || calls.Load() != 0 {
		t.Fatal("production loopback")
	}
	t.Setenv("APP_ENV", "development")
	f := NewFetcher()
	now := time.Now()
	f.now = func() time.Time { return now }
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			doc, err := f.Fetch(t.Context(), server.URL+"/client")
			if err != nil {
				t.Error(err)
				return
			}
			if doc.RedirectURIs[0] != "https://127.0.0.1/cb" {
				t.Error("shared mutation")
			}
			doc.RedirectURIs[0] = "changed"
			doc.Snapshot[0] = 0
		})
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatalf("concurrent fetches %d", calls.Load())
	}
	for i := range 9 {
		if _, err := f.Fetch(t.Context(), fmt.Sprintf("%s/%d", server.URL, i)); err != nil {
			t.Fatal(err)
		}
	}
	now = now.Add(59 * time.Second)
	if _, err := f.Fetch(t.Context(), server.URL+"/eleven"); !errors.Is(err, ErrRateLimited) || calls.Load() != 10 {
		t.Fatal("limit", err)
	}
	now = now.Add(4 * time.Minute)
	if doc, err := f.Fetch(t.Context(), server.URL+"/client"); err != nil || calls.Load() != 10 || doc.Snapshot[0] != '{' {
		t.Fatal("cache", err)
	}
	now = now.Add(time.Second)
	if _, err := f.Fetch(t.Context(), server.URL+"/client"); err != nil || calls.Load() != 11 {
		t.Fatal("expiry", err)
	}
	for i := range 35 {
		if i%9 == 0 {
			now = now.Add(time.Minute)
		}
		if _, err := f.Fetch(t.Context(), fmt.Sprintf("%s/new%d", server.URL, i)); err != nil {
			t.Fatal(err)
		}
	}
	if len(f.cache) != 32 {
		t.Fatal("cache unbounded")
	}
}

func TestFetchHoldsNoTransaction(t *testing.T) {
	pool := pgtest.PristinePool(t)
	f, _ := probe(t, func(w http.ResponseWriter, r *http.Request) {
		if pool.Stat().AcquiredConns() != 0 {
			t.Error("connection held")
		}
		respond(w, r)
	})
	if _, err := f.Fetch(t.Context(), clientID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Fetch(t.Context(), "https://8.8.8.8/a"); !errors.Is(err, externalapp.ErrClientID) {
		t.Fatal(err)
	}
}

func TestFetchRejectsWrongTLSHost(t *testing.T) {
	f, calls := probe(t, func(http.ResponseWriter, *http.Request) { t.Error("request reached wrong TLS host") })
	if _, err := f.Fetch(t.Context(), "https://wrong.example.org/client"); !errors.Is(err, ErrFetch) || calls.Load() != 1 {
		t.Fatal(err)
	}
}

func TestFetchChargesFailuresWithoutCaching(t *testing.T) {
	f := NewFetcher()
	var calls atomic.Int32
	f.client = publichttp.NewProbe(publichttp.ProbeOptions{
		Lookup: func(context.Context, string) ([]net.IPAddr, error) {
			calls.Add(1)
			return nil, errors.New("private resolver details")
		},
	})
	for range 10 {
		if _, err := f.Fetch(t.Context(), clientID); err != ErrFetch {
			t.Fatal(err)
		}
	}
	if _, err := f.Fetch(t.Context(), clientID); !errors.Is(err, ErrRateLimited) || calls.Load() != 10 {
		t.Fatal(err)
	}
}

func TestSharedFetchSurvivesFirstCancellation(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	f, calls := probe(t, func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
		respond(w, r)
	})
	first, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	go func() { _, err := f.Fetch(first, clientID); result <- err }()
	select {
	case <-started:
	case err := <-result:
		t.Fatal(err)
	}
	cancel()
	err := <-result
	close(release)
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err = f.Fetch(t.Context(), clientID); err != nil || calls.Load() != 1 {
		t.Fatalf("shared request canceled: %v (%d lookups)", err, calls.Load())
	}
}

// A canceled transport can report EOF without a read error.
type deadlineBody struct{ context.Context }

func (b deadlineBody) Read([]byte) (int, error) {
	<-b.Done()
	return 0, io.EOF
}

func TestFetchDeadlineAtEOF(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := NewFetcher()
		f.client.Transport = tripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(deadlineBody{r.Context()}),
			}, nil
		})
		if _, err := f.Fetch(t.Context(), clientID); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("deadline: %v", err)
		}
	})
}
