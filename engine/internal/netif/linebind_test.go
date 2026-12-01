package netif

import (
	"context"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"downloadmanagersquared/engine/internal/rate"
)

// A binding whose address the machine does not have (an adapter that lost its
// address or route) fails its dial: it never falls back to the default route.
// This covers the code path with a fake adapter; what Windows does with
// IP_UNICAST_IF on an adapter with no default route is manual, on the VM.
func TestABindingWithNoRouteFailsAndNeverUsesTheDefaultRoute(t *testing.T) {
	t.Parallel()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var accepted atomic.Int32
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			accepted.Add(1)
			c.Close()
		}
	}()
	lo := loopback(t)
	for name, iface := range map[string]Interface{
		"an address the PC does not have": func() Interface { i := lo; i.IPv4 = net.IPv4(192, 0, 2, 77); return i }(),
		"no IPv4 address at all":          func() Interface { i := lo; i.IPv4 = nil; i.IPv6 = net.IPv6loopback; return i }(),
	} {
		b := NewBinding(iface, rate.NewShaper())
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		c, err := b.DialContext(ctx, "tcp", ln.Addr().String())
		cancel()
		if err == nil {
			c.Close()
			t.Errorf("%s: the dial went through", name)
		}
		if _, err := b.ListenPacket(0); name == "no IPv4 address at all" && err == nil {
			t.Errorf("%s: a UDP socket was opened", name)
		}
		b.Close()
	}
	time.Sleep(100 * time.Millisecond)
	if n := accepted.Load(); n != 0 {
		t.Fatalf("the listener saw %d connections from a binding that has no route", n)
	}
}
