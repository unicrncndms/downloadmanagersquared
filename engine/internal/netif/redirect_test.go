package netif

import (
	"context"
	"crypto/x509"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
)

// An https server that redirects to http on the same host: the cookie, the
// login and the referer do not follow onto the clear-text hop, where anyone
// on the path would read them.
func TestHTTPSToHTTPRedirectDropsCookieLoginAndReferer(t *testing.T) {
	t.Parallel()
	var got http.Header
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { got = r.Header.Clone() }))
	defer plain.Close()
	tlsSrv := httptest.NewTLSServer(http.RedirectHandler(plain.URL, http.StatusFound))
	defer tlsSrv.Close()
	c := NewHTTPClient((&net.Dialer{}).DialContext)
	pool := x509.NewCertPool()
	pool.AddCert(tlsSrv.Certificate())
	c.Transport.(guardTransport).TLSClientConfig.RootCAs = pool
	req, _ := http.NewRequestWithContext(context.Background(), "GET", tlsSrv.URL, nil)
	req.Header.Set("Cookie", "sid=SECRET")
	req.Header.Set("Referer", "https://site.test/page")
	req.SetBasicAuth("user", "pass")
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if got == nil {
		t.Fatal("the redirect was not followed")
	}
	for _, h := range []string{"Cookie", "Authorization", "Referer"} {
		if v := got.Get(h); v != "" {
			t.Errorf("%s %q reached the http hop", h, v)
		}
	}
}
