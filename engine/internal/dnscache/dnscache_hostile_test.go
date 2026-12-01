package dnscache

import (
	"context"
	"fmt"
	"net"
	"sync/atomic"
	"testing"
	"time"
)

func TestAMillionDistinctNamesKeepTheCacheBounded(t *testing.T) {
	t.Parallel()
	now := time.Now()
	c := &Cache{Now: func() time.Time { return now }}
	ip := answer("192.0.2.1")
	for i := range 1_000_000 {
		c.Lookup(t.Context(), fmt.Sprint("h", i), ip)
	}
	c.mu.Lock()
	n := len(c.hits)
	c.mu.Unlock()
	if n > maxEntries {
		t.Fatalf("%d answers kept for names asked within the TTL", n)
	}
	now = now.Add(TTL + time.Second)
	for i := range 300 {
		c.Lookup(t.Context(), fmt.Sprint("x", i), ip)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.hits) > maxEntries {
		t.Fatalf("%d answers kept after they all expired", len(c.hits))
	}
}

func TestNamesWithATrailingDotOrOtherCaseShareOneKey(t *testing.T) {
	t.Parallel()
	var asks atomic.Int32
	c := &Cache{}
	look := func(context.Context) ([]net.IP, error) { asks.Add(1); return []net.IP{net.ParseIP("192.0.2.1")}, nil }
	for _, k := range []string{"ip4 files.example", "ip4 FILES.example", "ip4 Files.Example."} {
		c.Lookup(t.Context(), k, look)
	}
	if asks.Load() != 1 {
		t.Fatalf("%d lookups for one name", asks.Load())
	}
}

func TestAClockSetBackDoesNotKeepAnAnswerForever(t *testing.T) {
	t.Parallel()
	now := time.Now()
	c := &Cache{Now: func() time.Time { return now }}
	var asks atomic.Int32
	look := func(context.Context) ([]net.IP, error) { asks.Add(1); return []net.IP{net.ParseIP("192.0.2.1")}, nil }
	c.Lookup(t.Context(), "a", look)
	now = now.Add(-24 * time.Hour)
	c.Lookup(t.Context(), "a", look)
	if asks.Load() != 2 {
		t.Fatalf("an answer from the future was kept (%d lookups)", asks.Load())
	}
}

// The cache does not judge answers: 10 000 addresses are one answer, kept
// whole. Refusing a loopback answer for a public name is the download path's
// guard (netif.TestGuardRefusesWhatAServerChose); a CNAME loop is the
// resolver's, which ends it with an error that is not kept.
func TestAnAnswerOfTenThousandAddressesIsKeptWhole(t *testing.T) {
	t.Parallel()
	c := &Cache{}
	var ips []net.IP
	for i := range 10000 {
		ips = append(ips, net.IPv4(10, byte(i>>8), byte(i), 1))
	}
	got, err := c.Lookup(t.Context(), "big", func(context.Context) ([]net.IP, error) { return ips, nil })
	if err != nil || len(got) != 10000 {
		t.Fatalf("%d addresses, %v", len(got), err)
	}
}
