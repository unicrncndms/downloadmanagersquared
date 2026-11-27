package tunnel

import (
	"context"
	"net"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"downloadmanagersquared/engine/internal/netif"
	"downloadmanagersquared/engine/internal/netif/netiftest"
)

// answerDNS makes the tunnel server answer every A query with ip, on its own
// address inside the tunnel.
func answerDNS(t *testing.T, server *Tunnel, ip net.IP) {
	t.Helper()
	pc, err := server.ListenPacket(53)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	go func() {
		buf := make([]byte, 1500)
		for {
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			var m dnsmessage.Message
			if m.Unpack(buf[:n]) != nil || len(m.Questions) != 1 {
				continue
			}
			q := m.Questions[0]
			m.Header.Response = true
			if q.Type == dnsmessage.TypeA {
				m.Answers = []dnsmessage.Resource{{
					Header: dnsmessage.ResourceHeader{Name: q.Name, Type: q.Type, Class: q.Class, TTL: 60},
					Body:   &dnsmessage.AResource{A: [4]byte(ip.To4())},
				}}
			}
			if out, err := m.Pack(); err == nil {
				pc.WriteTo(out, from)
			}
		}
	}()
}

// A name looked up through a tunnel is asked of the tunnel's DNS only: a DNS
// server on the bare side (where netif's own lookups would go) hears nothing,
// whether the tunnel's server answers or not.
func TestALookupThroughATunnelSendsNothingOnTheBarePath(t *testing.T) {
	port, asked := netiftest.DNS(t, net.IPv4(192, 0, 2, 66), nil)
	old := netif.DNSPort
	netif.DNSPort = port
	t.Cleanup(func() { netif.DNSPort = old })

	server, client, _ := pair(t)
	answerDNS(t, server, net.IPv4(198, 51, 100, 9))
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	ips, err := client.LookupIP(ctx, "files.example")
	if err != nil || len(ips) != 1 || !ips[0].Equal(net.IPv4(198, 51, 100, 9)) {
		t.Fatalf("the tunnel's lookup gave %v, %v", ips, err)
	}
	if got := asked(); len(got) != 0 {
		t.Fatalf("the bare side's DNS server was asked %v", got)
	}

	// With the tunnel's DNS silent the lookup fails; it does not go bare.
	silent, cancel2 := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel2()
	server.Close()
	if ips, err := client.LookupIP(silent, "other.example"); err == nil {
		t.Fatalf("a lookup with the tunnel's DNS gone answered %v", ips)
	}
	if got := asked(); len(got) != 0 {
		t.Fatalf("after the tunnel's DNS went, the bare side's server was asked %v", got)
	}
}
