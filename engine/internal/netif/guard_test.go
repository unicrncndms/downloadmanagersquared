package netif

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
)

// fakePublic reports a loopback connection as coming from a public address.
type fakePublic struct{ net.Conn }

func (fakePublic) RemoteAddr() net.Addr {
	return &net.TCPAddr{IP: net.ParseIP("93.184.216.34"), Port: 80}
}

func TestGuardRefusesWhatAServerChose(t *testing.T) {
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
