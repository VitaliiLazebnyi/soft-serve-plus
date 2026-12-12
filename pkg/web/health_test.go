package web

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"
)

// A probe reuses the last ping for readinessTTL, so the anonymous /readyz
// route cannot take a database connection per request.
func TestReadinessCachesPing(t *testing.T) {
	now := time.Unix(1000, 0)
	c := &readiness{now: func() time.Time { return now }}
	pings := 0
	var result error
	ping := func(context.Context) error { pings++; return result }

	for range 5 {
		if err := c.check(context.Background(), ping); err != nil {
			t.Fatal(err)
		}
	}
	if pings != 1 {
		t.Fatalf("pings = %d, want 1", pings)
	}

	// A failure is seen once the cached answer expires.
	now = now.Add(readinessTTL)
	result = errors.New("down")
	if err := c.check(context.Background(), ping); err == nil {
		t.Fatal("err = nil after expiry, want the ping's error")
	}
	if pings != 2 {
		t.Fatalf("pings = %d, want 2", pings)
	}

	// A ping cut short by the caller is not kept.
	now = now.Add(readinessTTL)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_ = c.check(ctx, func(ctx context.Context) error { return ctx.Err() })
	result = nil
	if err := c.check(context.Background(), ping); err != nil {
		t.Fatalf("err = %v, want nil: a cancelled ping was cached", err)
	}
}

// A go get request takes a slot of the request limits, like the git routes.
func TestGoGetUnderRequestLimits(t *testing.T) {
	f := newOracleFixture(t)
	f.server.limits = &requestLimits{max: 1}
	if w := f.do(http.MethodGet, "/secret?go-get=1", ""); w.Code == http.StatusServiceUnavailable {
		t.Fatalf("go get under the limit: code = %d", w.Code)
	}

	release, ok := f.server.limits.acquire("192.0.2.1:1")
	if !ok {
		t.Fatal("no free slot")
	}
	defer release()
	if w := f.do(http.MethodGet, "/pub?go-get=1", ""); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("go get over the limit: code = %d, want 503", w.Code)
	}
}
