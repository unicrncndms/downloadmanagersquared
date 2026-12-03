package dnscache

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"
)

// TestReview03FirstCallerCanCancel: the first caller of an uncached name
// returns on its own cancellation while the resolver is still stuck.
func TestReview03FirstCallerCanCancel(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{})
	look := func(ctx context.Context) ([]net.IP, error) {
		close(started)
		<-release
		return []net.IP{net.IPv4(1, 2, 3, 4)}, nil
	}
	var c Cache
	ctx, cancel := context.WithCancel(context.Background())
	type result struct{ err error }
	res := make(chan result, 1)
	go func() {
		_, err := c.Lookup(ctx, "stuck.example", look)
		res <- result{err}
	}()
	<-started
	cancel()
	select {
	case r := <-res:
		if !errors.Is(r.err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", r.err)
		}
	case <-time.After(500 * time.Millisecond):
		close(release)
		<-res
		t.Fatal("the first caller kept waiting for the resolver after its context was cancelled")
	}
	select {
	case <-release:
	default:
		close(release)
	}
}
