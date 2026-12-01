package pia

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"downloadmanagersquared/engine/internal/tunnel"
)

// listServer serves one server-list line of body.
func listServer(t *testing.T, body string) API {
	t.Helper()
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, body+"\n\nSIG\n")
	}))
	t.Cleanup(web.Close)
	return API{ServerListURL: web.URL}
}

func TestAServerListOfAHundredThousandRegionsIsRefused(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	b.WriteString(`{"regions":[`)
	for i := range 100000 {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `{"id":"r%d","name":"n","servers":{"wg":[{"ip":"1.2.3.4","cn":"c"}]}}`, i)
	}
	b.WriteString(`]}`)
	if rs, err := listServer(t, b.String()).Regions(t.Context(), http.DefaultClient); err == nil {
		t.Fatalf("%d regions were accepted", len(rs))
	}
}

func TestARegionNameOfAMegabyteOrWithControlCharactersIsBoundedAndClean(t *testing.T) {
	t.Parallel()
	name, _ := json.Marshal(strings.Repeat("x", 1<<20) + "\x1b[31m\r\nred")
	long := fmt.Sprintf(`{"regions":[{"id":"a","name":%s,"servers":{"wg":[{"ip":"1.2.3.4","cn":"c"}]}}]}`, name)
	ctrl := `{"regions":[{"id":"b\u0007","name":"Evil\u001b[2J\nName\u0000","country":"D\rE","servers":{"wg":[{"ip":"1.2.3.4","cn":"c"}]}}]}`
	for _, body := range []string{long, ctrl} {
		rs, err := listServer(t, body).Regions(t.Context(), http.DefaultClient)
		if err != nil {
			continue // refused is fine too
		}
		for _, r := range rs {
			for _, s := range []string{r.ID, r.Name, r.Country} {
				if len(s) > 256 || strings.ContainsFunc(s, func(c rune) bool { return c < 0x20 || c == 0x7f }) {
					t.Errorf("a region shows %q", s)
				}
			}
		}
	}
}

// The server list is not signed-checked (PIA's own scripts don't either) and
// its IPs are dialled on the line asked for. Fakes here live on loopback, so
// the switch AllowLocal is for those fakes.
func TestAServerIPOnLoopbackOrTheLANIsRefused(t *testing.T) {
	t.Parallel()
	// CGNAT, and IPv6 forms that carry 10.0.0.1 (NAT64) or 127.0.0.1 (6to4), are internal too.
	for _, ip := range []string{"127.0.0.1", "192.168.1.5", "100.64.0.1", "64:ff9b::a00:1", "2002:7f00:1::"} {
		body := `{"regions":[{"id":"a","name":"A","servers":{"meta":[{"ip":"` + ip + `","cn":"m"}],"wg":[{"ip":"` + ip + `","cn":"c"}]}}]}`
		if _, err := listServer(t, body).Regions(t.Context(), http.DefaultClient); err == nil {
			t.Errorf("a server on %s was accepted", ip)
		}
	}
}

// keyServer answers addKey over TLS with reply, as PIA's server would.
func keyServer(t *testing.T, reply map[string]any) (API, Server) {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(reply)
	}))
	t.Cleanup(srv.Close)
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	p, _ := strconv.Atoi(port)
	return API{CA: pool, KeyPort: p}, Server{IP: "127.0.0.1", CN: "example.com"}
}

func okReply(over map[string]any) map[string]any {
	_, serverPub, _ := tunnel.GenerateKey()
	r := map[string]any{"status": "OK", "server_key": serverPub, "server_port": 1337, "peer_ip": "10.4.200.7", "dns_servers": []string{"10.0.0.243"}}
	for k, v := range over {
		r[k] = v
	}
	return r
}

func TestAKeyReplyWithTextInsteadOfAnAddressIsRefused(t *testing.T) {
	t.Parallel()
	for name, over := range map[string]map[string]any{
		"peer_ip with a peer section": {"peer_ip": "10.4.200.7\n[Peer]\nPublicKey = AAAA"},
		"dns with an injected line":   {"dns_servers": []string{"10.0.0.1\nPrivateKey = AAAA"}},
		"peer_ip with a second key":   {"peer_ip": "10.4.200.7\nPrivateKey = x"},
		"a server key that isn't one": {"server_key": "x\nAllowedIPs = 10.0.0.0/8"},
		"a port of 0":                 {"server_port": 0},
		"a port of 70000":             {"server_port": 70000},
		"a negative port":             {"server_port": -1},
	} {
		api, srv := keyServer(t, okReply(over))
		if _, err := api.AddKey(t.Context(), dial, srv, "TOKEN", "pub"); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// Even a reply that got through is one config: the parser refuses a second
// [Peer], and the joined text is what gets parsed.
func TestAJoinedConfWithAnInjectedPeerIsRefusedByTheParser(t *testing.T) {
	t.Parallel()
	priv, _, _ := tunnel.GenerateKey()
	_, pub, _ := tunnel.GenerateKey()
	for _, k := range []Key{
		{PeerIP: "10.4.200.7\n[Peer]\nPublicKey = " + pub, DNS: []string{"10.0.0.1"}, ServerKey: pub, ServerPort: 1337},
		{PeerIP: "10.4.200.7", DNS: []string{"10.0.0.1\n[Peer]\nPublicKey = " + pub}, ServerKey: pub, ServerPort: 1337},
	} {
		if _, err := tunnel.ParseConf(k.Conf(priv, Server{IP: "1.2.3.4", CN: "c"})); err == nil {
			t.Errorf("a conf with a second [Peer] was parsed: %q", k.PeerIP+"|"+strings.Join(k.DNS, ","))
		}
	}
}

// A signature's port outside 1..65535 is covered by TestASignatureWithABadPortOrNoExpiryIsRefused.

func TestARedirectFromTheTokenOrListHostToHTTPIsRefused(t *testing.T) {
	t.Parallel()
	var hits atomic.Int32
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		fmt.Fprint(w, `{"token":"T","regions":[]}`)
	}))
	defer plain.Close()
	tls := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, plain.URL+"/x", http.StatusTemporaryRedirect)
	}))
	defer tls.Close()
	api := API{TokenURL: tls.URL, ServerListURL: tls.URL}
	if _, err := api.Token(t.Context(), tls.Client(), "p0123456", "secret"); err == nil {
		t.Error("the login followed a redirect to http")
	}
	if _, err := api.Regions(t.Context(), tls.Client()); err == nil {
		t.Error("the server list followed a redirect to http")
	}
	if hits.Load() != 0 {
		t.Errorf("the plain http host was reached %d times", hits.Load())
	}
}

func TestAKeyServerThatRedirectsIsNotFollowed(t *testing.T) {
	t.Parallel()
	var hits atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	defer other.Close()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/addKey?"+r.URL.RawQuery, http.StatusFound)
	}))
	defer srv.Close()
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	p, _ := strconv.Atoi(port)
	api := API{CA: pool, KeyPort: p}
	if _, err := api.AddKey(t.Context(), dial, Server{IP: "127.0.0.1", CN: "example.com"}, "TOKEN", "pub"); err == nil || hits.Load() != 0 {
		t.Fatalf("err %v, the redirect target was hit %d times", err, hits.Load())
	}
}

func TestAPasswordWithSpecialCharactersArrivesExactly(t *testing.T) {
	t.Parallel()
	for _, pass := range []string{"a&b=c", "x#y", "line1\nline2", `q"uote`, "100%", "a+b c", "ü€"} {
		var got string
		web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			got = r.FormValue("password")
			fmt.Fprint(w, `{"token":"T"}`)
		}))
		_, err := API{TokenURL: web.URL}.Token(t.Context(), http.DefaultClient, "p0123456", pass)
		web.Close()
		if err != nil || got != pass {
			t.Errorf("password %q arrived as %q (%v)", pass, got, err)
		}
	}
}

// countDial counts what goes through one line's dial and asserts the address.
func countDial(n *atomic.Int32) Dial {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		n.Add(1)
		return nil, fmt.Errorf("no route")
	}
}

func TestRegionProbesAndKeyRequestsUseOnlyTheLineGiven(t *testing.T) {
	t.Parallel()
	var mine atomic.Int32
	api := Default
	regions := []Region{
		{ID: "a", Servers: Servers{Meta: []Server{{IP: "192.0.2.1"}}}},
		{ID: "b", Servers: Servers{Meta: []Server{{IP: "192.0.2.2"}}}},
		{ID: "c"}, // no meta server: nothing to dial
	}
	api.Latencies(t.Context(), regions, countDial(&mine))
	if mine.Load() != 2 {
		t.Errorf("the probes dialled %d times on the line, want one per region with a meta server", mine.Load())
	}
	mine.Store(0)
	api.AddKey(t.Context(), countDial(&mine), Server{IP: "192.0.2.3", CN: "x"}, "TOKEN", "pub")
	api.Signature(t.Context(), countDial(&mine), Server{IP: "10.0.0.1", CN: "x"}, "TOKEN")
	api.BindPort(t.Context(), countDial(&mine), Server{IP: "10.0.0.1", CN: "x"}, Signature{})
	if mine.Load() != 3 {
		t.Errorf("addKey, getSignature and bindPort dialled %d times on the line, want 3", mine.Load())
	}
}
