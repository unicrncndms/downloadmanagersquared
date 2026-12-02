package netif

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
)

// An IPv6 address that carries an internal IPv4 one (a NAT64 or 6to4 gateway, or
// the old compatible form) is as internal as that address; a public one is not.
func TestInternalIPSeesIPv4InsideIPv6(t *testing.T) {
	t.Parallel()
	for ip, want := range map[string]bool{
		"::ffff:127.0.0.1": true, "::127.0.0.1": true, "::10.0.0.1": true,
		"64:ff9b::7f00:1": true, "64:ff9b::a00:1": true, "64:ff9b::c0a8:101": true,
		"2002:7f00:1::": true, "2002:c0a8:101::": true, "2002:a9fe:a9fe::": true,
		"64:ff9b::5db8:d822": false, "2002:5db8:d822::": false, "2606:4700::1111": false, "93.184.216.34": false,
	} {
		if got := InternalIP(net.ParseIP(ip)); got != want {
			t.Errorf("InternalIP(%s) = %v, want %v", ip, got, want)
		}
	}
}

// fakePublic reports a loopback connection as coming from a public address.
type fakePublic struct{ net.Conn }

func (fakePublic) RemoteAddr() net.Addr {
	return &net.TCPAddr{IP: net.ParseIP("93.184.216.34"), Port: 80}
}

func TestGuardRefusesWhatAServerChose(t *testing.T) {
	t.Parallel()
	lan := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) }))
	defer lan.Close()
	lan2 := httptest.NewServer(http.RedirectHandler(lan.URL, http.StatusFound))
	defer lan2.Close()
	pub := httptest.NewServer(http.RedirectHandler(lan.URL, http.StatusFound))
	defer pub.Close()
	pubAddr := pub.Listener.Addr().String()
	var d net.Dialer
	c := NewHTTPClient(func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr == "pub.test:80" {
			conn, err := d.DialContext(ctx, network, pubAddr)
			return fakePublic{conn}, err
		}
		return d.DialContext(ctx, network, addr)
	})
	get := func(url string, serverChosen bool) error {
		req, _ := http.NewRequestWithContext(WithGuard(context.Background(), serverChosen), "GET", url, nil)
		resp, err := c.Do(req)
		if err == nil {
			resp.Body.Close()
		}
		return err
	}
	if err := get("http://pub.test:80/", false); !errors.Is(err, ErrInternalTarget) {
		t.Errorf("public host redirecting to loopback: err = %v, want refused", err)
	}
	if err := get(lan.URL, false); err != nil {
		t.Errorf("user link to a loopback host: %v", err)
	}
	if err := get(lan2.URL, false); err != nil {
		t.Errorf("loopback host redirecting to loopback: %v", err)
	}
	if err := get(lan.URL, true); !errors.Is(err, ErrInternalTarget) {
		t.Errorf("server-chosen loopback link: err = %v, want refused", err)
	}
}

func TestGuardRejectsInternalLiteralBeforeBinding(t *testing.T) {
	t.Parallel()
	var binding Binding // no local address: reaching dialRaw would return ErrNoIPv4/6
	ctx := WithGuard(t.Context(), true)
	for _, addr := range []string{"127.0.0.1:80", "[fe80::1%12]:80"} {
		if _, err := binding.DialContext(ctx, "tcp", addr); !errors.Is(err, ErrInternalTarget) {
			t.Errorf("DialContext(%s): got %v, want ErrInternalTarget", addr, err)
		}
	}
}

func TestGuardedDialUsesOnlyCheckedAddresses(t *testing.T) {
	t.Parallel()
	replies := [][]net.IP{
		{net.ParseIP("127.0.0.1"), net.ParseIP("93.184.216.34")},
		{net.ParseIP("127.0.0.1")},
	}
	lookup := func(_ context.Context, host string) ([]net.IP, error) {
		if host != "mirror.test" {
			t.Fatalf("unexpected lookup of %s", host)
		}
		ips := replies[0]
		replies = replies[1:]
		return ips, nil
	}
	var calls []string
	stopped := errors.New("dial stopped by test")
	dial := GuardedDial(lookup, func(_ context.Context, _, addr string) (net.Conn, error) {
		calls = append(calls, addr)
		return nil, stopped
	})
	ctx := WithGuard(t.Context(), true)
	if _, err := dial(ctx, "tcp", "mirror.test:80"); !errors.Is(err, stopped) {
		t.Fatalf("public candidate: %v", err)
	}
	if _, err := dial(ctx, "tcp", "mirror.test:80"); !errors.Is(err, ErrInternalTarget) {
		t.Fatalf("changed DNS answer: %v", err)
	}
	if _, err := dial(WithGuard(t.Context(), false), "tcp", "127.0.0.1:80"); !errors.Is(err, stopped) {
		t.Fatalf("explicit LAN destination: %v", err)
	}
	if len(calls) != 2 || calls[0] != "93.184.216.34:80" || calls[1] != "127.0.0.1:80" {
		t.Errorf("unexpected dial destinations: %v", calls)
	}
}
