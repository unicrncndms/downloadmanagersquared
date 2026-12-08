package netif

import (
	"context"
	"crypto/x509"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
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

// A redirect to another host does not carry the Referer: not the one we sent,
// and not the address of the hop that redirected (Go sets that one itself).
func TestRedirectToAnotherHostDropsTheReferer(t *testing.T) {
	t.Parallel()
	var got http.Header
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { got = r.Header.Clone() }))
	defer other.Close()
	target := strings.Replace(other.URL, "127.0.0.1", "localhost", 1) // another host name
	first := httptest.NewServer(http.RedirectHandler(target+"/file", http.StatusFound))
	defer first.Close()
	c := NewHTTPClient((&net.Dialer{}).DialContext)
	for _, referer := range []string{"https://site.test/page?x=1", ""} {
		got = nil
		req, _ := http.NewRequestWithContext(context.Background(), "GET", first.URL+"/dl?token=abc", nil)
		if referer != "" {
			req.Header.Set("Referer", referer)
		}
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if got == nil {
			t.Fatal("the redirect was not followed")
		}
		if v := got.Get("Referer"); v != "" {
			t.Errorf("Referer %q reached the other host (sent %q)", v, referer)
		}
	}
}

// Within one host the Referer stays: some sites refuse a file without it.
func TestRedirectWithinOneHostKeepsTheReferer(t *testing.T) {
	t.Parallel()
	var got string
	mux := http.NewServeMux()
	mux.HandleFunc("/dl", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/file", http.StatusFound) })
	mux.HandleFunc("/file", func(w http.ResponseWriter, r *http.Request) { got = r.Header.Get("Referer") })
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := NewHTTPClient((&net.Dialer{}).DialContext)
	req, _ := http.NewRequestWithContext(context.Background(), "GET", srv.URL+"/dl", nil)
	req.Header.Set("Referer", "https://site.test/page")
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if got != "https://site.test/page" {
		t.Errorf("Referer = %q", got)
	}
}

// After a hop to another host, a later hop on that host does not bring the page's Referer back.
func TestRefererStaysOffForTheRestOfTheChain(t *testing.T) {
	t.Parallel()
	var got string
	mux := http.NewServeMux()
	mux.HandleFunc("/a", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/file", http.StatusFound) })
	mux.HandleFunc("/file", func(w http.ResponseWriter, r *http.Request) { got = r.Header.Get("Referer") })
	cdn := httptest.NewServer(mux)
	defer cdn.Close()
	first := httptest.NewServer(http.RedirectHandler(strings.Replace(cdn.URL, "127.0.0.1", "localhost", 1)+"/a", http.StatusFound))
	defer first.Close()
	c := NewHTTPClient((&net.Dialer{}).DialContext)
	req, _ := http.NewRequestWithContext(context.Background(), "GET", first.URL+"/dl", nil)
	req.Header.Set("Referer", "https://site.test/page?x=1")
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if got != "" {
		t.Errorf("Referer %q came back on the second hop", got)
	}
}
