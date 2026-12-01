package netif

import (
	"context"
	"crypto/x509"
	"encoding/binary"
	"math/rand"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"downloadmanagersquared/engine/internal/netif/netiftest"
	"downloadmanagersquared/engine/internal/rate"
)

func TestStunAnswersThatLieAboutTheirSizesGiveAnErrorNotAPanic(t *testing.T) {
	t.Parallel()
	_, txid := stunRequest()
	head := func(attrs []byte, claimed int) []byte {
		b := make([]byte, 20, 20+len(attrs))
		binary.BigEndian.PutUint16(b[0:], stunBindSuccess)
		binary.BigEndian.PutUint16(b[2:], uint16(claimed))
		binary.BigEndian.PutUint32(b[4:], stunMagic)
		copy(b[8:], txid[:])
		return append(b, attrs...)
	}
	attr := func(typ uint16, val []byte, claimed int) []byte {
		b := make([]byte, 4, 4+len(val))
		binary.BigEndian.PutUint16(b[0:], typ)
		binary.BigEndian.PutUint16(b[2:], uint16(claimed))
		return append(b, val...)
	}
	good := []byte{0, 1, 0, 0, 1, 2, 3, 4}
	for name, b := range map[string][]byte{
		"empty":                        nil,
		"header only, length 100":      head(nil, 100),
		"attribute length past packet": head(attr(attrXorMapped, good, 60000), 12),
		"truncated attribute":          head(attr(attrXorMapped, good[:3], 8), 7),
		"bad family 0":                 head(attr(attrXorMapped, []byte{0, 0, 0, 0, 1, 2, 3, 4}, 8), 12),
		"bad family 255":               head(attr(attrXorMapped, []byte{0, 255, 0, 0, 1, 2, 3, 4}, 8), 12),
		"IPv6 family, IPv4 bytes":      head(attr(attrMapped, good, 8), 12),
		"1-byte attribute":             head(attr(attrMapped, []byte{1}, 1), 5),
		"length not padded":            head(attr(attrMapped, good, 5), 12),
	} {
		if ip, err := parseStunResponse(b, txid); err == nil && ip == nil {
			t.Errorf("%s: no error and no address", name)
		} else if err == nil && name != "IPv6 family, IPv4 bytes" && name != "length not padded" {
			t.Errorf("%s: gave %v", name, ip)
		}
	}
	// Anything at all: no panic.
	r := rand.New(rand.NewSource(1))
	for range 20000 {
		b := make([]byte, r.Intn(80))
		r.Read(b)
		if len(b) >= 20 {
			binary.BigEndian.PutUint16(b[0:], stunBindSuccess)
			binary.BigEndian.PutUint32(b[4:], stunMagic)
			copy(b[8:], txid[:])
		}
		parseStunResponse(b, txid)
	}
}

// A forged DNS answer sends an https link to a host with another certificate:
// the TLS name check fails. For plain http the answer is used, as the privacy
// map states (nothing to check the server against).
func TestAForgedDNSAnswerFailsTheTLSNameCheckButPlainHTTPFollowsIt(t *testing.T) {
	t.Parallel()
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) }))
	defer tlsSrv.Close()
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) }))
	defer plain.Close()
	var d net.Dialer
	forged := func(target string) func(context.Context, string, string) (net.Conn, error) {
		return func(ctx context.Context, network, _ string) (net.Conn, error) {
			return d.DialContext(ctx, network, target)
		}
	}
	c := NewHTTPClient(forged(tlsSrv.Listener.Addr().String()))
	pool := x509.NewCertPool()
	pool.AddCert(tlsSrv.Certificate())
	c.Transport.(guardTransport).Transport.TLSClientConfig.RootCAs = pool // so only the name can fail
	if resp, err := c.Get("https://bank.example/"); err == nil {
		resp.Body.Close()
		t.Fatal("an https link followed a forged answer to a host with another certificate")
	} else if !strings.Contains(err.Error(), "certificate") {
		t.Fatalf("failed, but not on the certificate: %v", err)
	}
	c = NewHTTPClient(forged(plain.Listener.Addr().String()))
	resp, err := c.Get("http://bank.example/")
	if err != nil {
		t.Fatalf("plain http: %v", err)
	}
	resp.Body.Close()
}

// The public resolvers are asked only by a binding whose adapter lists no DNS
// server, 1.1.1.1 first. (An answer of loopback or a private address for a
// public name is refused by the download guard: TestGuardRefusesWhatAServerChose.)
func TestThePublicFallbackResolversAreUsedOnlyWithoutAdapterDNS(t *testing.T) {
	t.Parallel()
	own := []net.IP{net.IPv4(192, 168, 1, 1)}
	lo := loopback(t)
	lo.DNS = own
	if b := NewBinding(lo, rate.NewShaper()); len(b.dns) != 1 || !b.dns[0].Equal(own[0]) {
		t.Errorf("an adapter with DNS asks %v", b.dns)
	}
	lo.DNS = nil
	b := NewBinding(lo, rate.NewShaper())
	if len(b.dns) != 2 || !b.dns[0].Equal(net.IPv4(1, 1, 1, 1)) || !b.dns[1].Equal(net.IPv4(8, 8, 8, 8)) {
		t.Errorf("an adapter without DNS asks %v, want 1.1.1.1 then 8.8.8.8", b.dns)
	}
}

// A lookup goes to the binding's own DNS server and no other.
func TestALookupAsksOnlyTheBindingsOwnServer(t *testing.T) {
	ownPort, ownAsked := netiftest.DNS(t, net.IPv4(192, 0, 2, 1), nil)
	_, otherAsked := netiftest.DNS(t, net.IPv4(192, 0, 2, 2), nil)
	old := DNSPort
	DNSPort = ownPort
	t.Cleanup(func() { DNSPort = old })
	lo := loopback(t)
	lo.DNS = []net.IP{net.IPv4(127, 0, 0, 1)}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err := NewBinding(lo, rate.NewShaper()).LookupIP(ctx, "files.example"); err != nil {
		t.Fatal(err)
	}
	if len(ownAsked()) == 0 || len(otherAsked()) != 0 {
		t.Fatal("the lookup did not go to its own server alone")
	}
}
