package themedata

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/themeproto/refs"
)

// A request for private data is refused before any read: the directory is never asked.
func TestDeveloperThemeDataRefusesPrivateRequests(t *testing.T) {
	store := uuid.New()
	s := New(Deps{Markets: func(context.Context, uuid.UUID) (*data.MarketDirectory, error) {
		t.Fatal("a refused request reached the store")
		return nil, nil
	}})
	request := data.PageDataRequest{Route: data.Route{Kind: "product", Path: "public-shirt", Page: 1}, PerPage: 24, CollectionProducts: 12}
	bad := request
	bad.Route.Kind = "order"
	if _, err := s.Page(context.Background(), store, data.Context{}, bad); !errors.Is(err, ErrInvalid) {
		t.Fatalf("private route: %v", err)
	}
	bad = request
	bad.Refs = []data.Ref{{Kind: "customer", ID: "1"}}
	if _, err := s.Page(context.Background(), store, data.Context{}, bad); !errors.Is(err, ErrInvalid) {
		t.Fatalf("private ref: %v", err)
	}
	bad = request
	bad.DataPlan = &refs.DataPlan{Version: 1, Selections: []refs.DataSelection{{Root: refs.Ref{Kind: "customer", ID: "1"}, Path: []refs.DataStep{{Namespace: "private", Key: "email"}}}}}
	if _, err := s.Page(context.Background(), store, data.Context{}, bad); !errors.Is(err, ErrInvalid) {
		t.Fatalf("private plan: %v", err)
	}
	bad = request
	bad.Route.Path = "https://127.0.0.1/admin"
	if _, err := s.Page(context.Background(), store, data.Context{}, bad); !errors.Is(err, ErrInvalid) {
		t.Fatalf("URL as a path: %v", err)
	}
	if _, err := s.Page(context.Background(), store, data.Context{Market: "https://example.test", Locale: "en_US"}, request); !errors.Is(err, ErrInvalid) {
		t.Fatalf("origin as a market: %v", err)
	}
	if _, err := s.Products(context.Background(), store, data.Context{}, data.ProductQuery{PerPage: 49}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("oversized product page: %v", err)
	}
	if _, err := s.Reviews(context.Background(), store, data.ReviewRequest{ProductID: 0}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("review request without a product: %v", err)
	}
	if _, err := s.Page(context.Background(), uuid.Nil, data.Context{}, request); !errors.Is(err, ErrInvalid) {
		t.Fatalf("request without a store: %v", err)
	}
}

func TestDeveloperThemeDataLimitsReleasePermits(t *testing.T) {
	store := uuid.New()
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	down := errors.New("directory unavailable")
	s := New(Deps{Markets: func(ctx context.Context, id uuid.UUID) (*data.MarketDirectory, error) {
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) > 20*time.Second {
			t.Error("read lacks bounded deadline")
		}
		if id == store {
			started <- struct{}{}
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return nil, down
	}})
	request := data.PageDataRequest{Route: data.Route{Kind: "index"}}
	done := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() { _, err := s.Page(context.Background(), store, data.Context{}, request); done <- err }()
	}
	<-started
	<-started
	if _, err := s.Page(context.Background(), store, data.Context{}, request); !errors.Is(err, ErrBusy) {
		t.Fatalf("tenant budget ignored: %v", err)
	}
	if _, err := s.Page(context.Background(), uuid.New(), data.Context{}, request); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("other tenant blocked or failure not reported: %v", err)
	}
	close(release)
	for i := 0; i < 2; i++ {
		if err := <-done; !errors.Is(err, ErrUnavailable) {
			t.Fatal(err)
		}
	}
	if len(s.active) != 0 || s.total != 0 {
		t.Fatal("a failed read leaked permits")
	}
}

func TestThemeDataDeviceQuotaLeavesRoomForAnotherDevice(t *testing.T) {
	store := uuid.New()
	device := uuid.New()
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	s := New(Deps{Markets: func(ctx context.Context, _ uuid.UUID) (*data.MarketDirectory, error) {
		started <- struct{}{}
		select {
		case <-release:
			return &data.MarketDirectory{}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}})
	done := make(chan error, 2)
	go func() { _, e := s.Directory(WithDevice(context.Background(), device), store); done <- e }()
	<-started
	ctx, cancel := context.WithTimeout(WithDevice(context.Background(), device), 100*time.Millisecond)
	defer cancel()
	if _, e := s.Directory(ctx, store); !errors.Is(e, ErrBusy) {
		close(release)
		<-done
		t.Fatalf("same device consumed another slot: %v", e)
	}
	go func() { _, e := s.Directory(WithDevice(context.Background(), uuid.New()), store); done <- e }()
	<-started
	close(release)
	for range 2 {
		if e := <-done; e != nil {
			t.Fatal(e)
		}
	}
}
