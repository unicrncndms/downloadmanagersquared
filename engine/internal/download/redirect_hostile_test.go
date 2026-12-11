package download

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"downloadmanagersquared/engine/internal/netif"
)

// Redirects, mirrors and cookies (security test ticket 05): what a server
// names stays on the public web, and the browser's cookie stays on the site
// it was the browser's for.

// fakePublic reports a loopback connection as coming from a public address.
type fakePublic struct{ net.Conn }

func (fakePublic) RemoteAddr() net.Addr {
	return &net.TCPAddr{IP: net.ParseIP("93.184.216.34"), Port: 80}
}

// webOf is a client whose names are all fake: each host in public is a public
// address served by that backend; any other name or address (an IP, a LAN
// name, a name rebound to 127.0.0.1) connects to victim on loopback, where
// the connected address is internal. The guard looks at the connected
// address, after DNS, so this is what a rebound name looks like to it.
func webOf(public map[string]string, victim string) *http.Client {
	var d net.Dialer
	return netif.NewHTTPClient(func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, _, _ := net.SplitHostPort(addr)
		if backend, ok := public[host]; ok {
			c, err := d.DialContext(ctx, "tcp", backend)
			return fakePublic{c}, err
		}
		return d.DialContext(ctx, "tcp", victim)
	})
}

func hostOfServer(s *httptest.Server) string { return s.Listener.Addr().String() }

// seen records the headers of each request a server got.
type seen struct {
	mu   sync.Mutex
	reqs []http.Header
}

func (s *seen) add(r *http.Request) {
	s.mu.Lock()
	s.reqs = append(s.reqs, r.Header.Clone())
	s.mu.Unlock()
}
func (s *seen) all() []http.Header {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]http.Header{}, s.reqs...)
}

func TestRedirectToAnInternalAddressIsRefused(t *testing.T) {
	t.Parallel()
	// Every target's path carries tok: only a request for it is a bypass. Another
	// parallel test's retry can reach this random port once the OS reuses it.
	tok := rand.Text()
	var victimHits atomic.Int64
	victim := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Path, tok) {
			t.Logf("a stray request reached the internal server: %s %s", r.Method, r.URL)
			http.NotFound(w, r)
			return
		}
		victimHits.Add(1)
		w.Write([]byte("secret"))
	}))
	defer victim.Close()
	pub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if to := r.URL.Query().Get("to"); to != "" {
			http.Redirect(w, r, to, http.StatusFound)
			return
		}
		w.Header().Set("Content-Disposition", `attachment; filename="ok.bin"`)
		w.Write([]byte("fine"))
	}))
	defer pub.Close()
	client := webOf(map[string]string{"pub.test": hostOfServer(pub), "pub2.test": hostOfServer(pub)}, hostOfServer(victim))
	port := victim.Listener.Addr().(*net.TCPAddr).Port
	for _, to := range []string{
		fmt.Sprintf("http://127.0.0.1:%d/x-"+tok, port),
		"http://10.0.0.1/x-" + tok,
		"http://172.16.0.1/x-" + tok,
		"http://192.168.1.1/x-" + tok,
		"http://169.254.169.254/latest/meta-data/" + tok,
		"http://100.64.0.1/x-" + tok, // carrier-grade NAT
		fmt.Sprintf("http://[::1]:%d/x-"+tok, port),
		"http://[fd00::1]/x-" + tok,
		"http://[::ffff:10.0.0.1]/x-" + tok,
		"http://0.0.0.0/x-" + tok,
		"http://rebound.test/x-" + tok,  // a name that resolves to 127.0.0.1
		"http://printer.local/x-" + tok, // an internal name
	} {
		_, err := testHTTPProbe(context.Background(), client, Link{URL: "http://pub.test/r?to=" + url.QueryEscape(to)}, "")
		if !errors.Is(err, netif.ErrInternalTarget) {
			t.Errorf("redirect to %s: err = %v, want refused", to, err)
		}
	}
	if n := victimHits.Load(); n != 0 {
		t.Errorf("%d requests reached the internal server", n)
	}
	// Control: the guard lets a public redirect through.
	if _, err := testHTTPProbe(context.Background(), client, Link{URL: "http://pub.test/r?to=" + url.QueryEscape("http://pub2.test/ok")}, ""); err != nil {
		t.Errorf("public to public: %v", err)
	}
	// The whole download: nothing is saved and the internal server is never asked.
	d, s, dir := hostileRun2(t, client, "http://pub.test/r?to="+url.QueryEscape(fmt.Sprintf("http://127.0.0.1:%d/x-"+tok, port)), 5*time.Second)
	_ = d
	if s.Status == StatusCompleted || len(saved(t, dir)) != 0 || victimHits.Load() != 0 {
		t.Errorf("download: %s, files %v, internal hits %d", s.Status, saved(t, dir), victimHits.Load())
	}
}

// hostileRun2 is hostileRun on a client of its own.
func hostileRun2(t *testing.T, client *http.Client, url string, within time.Duration) (*Download, Summary, string) {
	t.Helper()
	dir := t.TempDir()
	env := &testEnv{ifaces: []Iface{{ID: "eth", Conns: 1, Client: client}}, main: "eth", finished: make(chan struct{})}
	d := New(env, State{ID: "h", URL: url, Dir: dir, Size: -1})
	d.Start()
	t.Cleanup(func() { d.Stop(StatusPaused) })
	return d, settle(d, within), dir
}

func TestRedirectLoopStopsAtTenHops(t *testing.T) {
	t.Parallel()
	var n atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, fmt.Sprintf("/loop/%d", n.Add(1)), http.StatusFound)
	}))
	defer srv.Close()
	_, err := testHTTPProbe(context.Background(), netif.NewHTTPClient((&net.Dialer{}).DialContext), Link{URL: srv.URL + "/loop"}, "")
	if err == nil || !strings.Contains(err.Error(), "10 redirects") {
		t.Fatalf("err = %v, want stopped after 10 redirects", err)
	}
	if n.Load() != 10 {
		t.Errorf("%d requests, want 10", n.Load())
	}
}

func TestRedirectToAnotherSchemeIsRefused(t *testing.T) {
	t.Parallel()
	var victimHits atomic.Int64
	victim := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { victimHits.Add(1) }))
	defer victim.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", r.URL.Query().Get("to"))
		w.WriteHeader(http.StatusFound)
	}))
	defer srv.Close()
	for _, to := range []string{"ftp://" + hostOfServer(victim) + "/x", "file:///C:/Windows/win.ini", "javascript:alert(1)", "data:text/plain,hi", "gopher://127.0.0.1/x"} {
		_, err := testHTTPProbe(context.Background(), netif.NewHTTPClient((&net.Dialer{}).DialContext), Link{URL: srv.URL + "/?to=" + url.QueryEscape(to)}, "")
		if err == nil {
			t.Errorf("redirect to %s was followed", to)
		}
	}
	if victimHits.Load() != 0 {
		t.Error("the server behind the ftp URL was reached")
	}
}

// What the browser's Cookie header does across redirects is Go's rule (its
// client drops it when the host changes to one that is not the same or a
// sub-domain); this pins it so a library change fails the build.
func TestCookieDoesNotFollowARedirectToAnotherDomain(t *testing.T) {
	t.Parallel()
	var a, b seen
	srvB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { b.add(r); w.Write([]byte("x")) }))
	defer srvB.Close()
	srvA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.add(r)
		http.Redirect(w, r, r.URL.Query().Get("to"), http.StatusFound)
	}))
	defer srvA.Close()
	client := webOf(map[string]string{"site.test": hostOfServer(srvA), "sub.site.test": hostOfServer(srvB), "other.test": hostOfServer(srvB), "notsite.test": hostOfServer(srvB)}, hostOfServer(srvB))
	for _, c := range []struct {
		to         string
		wantCookie bool
	}{
		{"http://other.test/f", false},
		{"http://notsite.test/f", false}, // ends in "site.test" but is not a sub-domain
		{"http://sub.site.test/f", true}, // a sub-domain: Go's rule keeps it
	} {
		b.mu.Lock()
		b.reqs = nil
		b.mu.Unlock()
		_, err := testHTTPProbe(context.Background(), client, Link{URL: "http://site.test/r?to=" + url.QueryEscape(c.to), Cookie: "sid=SECRET"}, "")
		if err != nil {
			t.Fatalf("%s: %v", c.to, err)
		}
		got := b.all()
		if len(got) == 0 {
			t.Fatalf("%s: not reached", c.to)
		}
		if has := got[0].Get("Cookie") != ""; has != c.wantCookie {
			t.Errorf("redirect to %s: Cookie sent = %v, want %v", c.to, has, c.wantCookie)
		}
	}
}

// A mirror on the source's own host is another URL: it gets no cookie, login
// or referer, since a server named it (moveTo gives them to the source URL only).
func TestSameHostMirrorGetsNoCookie(t *testing.T) {
	t.Parallel()
	st := State{URL: "https://site.test/f.bin", Cookie: "sid=SECRET", Referer: "https://site.test/page", Login: "u:p",
		Mirrors: []Mirror{{URL: "https://site.test/f.bin"}, {URL: "https://site.test/mirror/f.bin", Guard: true}}}
	var l Link
	l.moveTo("https://site.test/mirror/f.bin", st)
	if l.Cookie != "" || l.Referer != "" || l.Login != "" || !l.Guard {
		t.Fatalf("mirror link %+v", l)
	}
	l.moveTo(st.URL, st)
	if l.Cookie != "sid=SECRET" {
		t.Fatal("the source URL lost its cookie")
	}
}

// A cookie or referer holding a line break or NUL is no header injection: the
// request is not sent. (A 1 MiB cookie is the server's to refuse; it only costs the request.)
func TestHostileCookieIsNotSentAsAHeader(t *testing.T) {
	t.Parallel()
	var got atomic.Int64
	var raw atomic.Value
	url := rawServer(t, func(c net.Conn, r *http.Request) { got.Add(1); raw.Store(r.Header.Clone()); reply(c, "200 OK", 0, nil) })
	for _, v := range []string{"a=b\r\nX-Injected: 1", "a=b\nX-Injected: 1", "a=b\x00c"} {
		_, err := testHTTPProbe(context.Background(), netif.NewHTTPClient((&net.Dialer{}).DialContext), Link{URL: url + "/x", Cookie: Secret(v)}, "")
		if err == nil {
			t.Errorf("cookie %q was sent", v)
		}
		_, err = testHTTPProbe(context.Background(), netif.NewHTTPClient((&net.Dialer{}).DialContext), Link{URL: url + "/x", Referer: v}, "")
		if err == nil {
			t.Errorf("referer %q was sent", v)
		}
	}
	if got.Load() != 0 {
		t.Errorf("%d requests reached the server", got.Load())
	}
}

// The Summary the engine sends the extension, and the state it saves, hold no
// cookie value: Secret marshals as nothing in a Summary (the state keeps it sealed, see secret_test.go).
func TestSummaryJSONHoldsNoCookie(t *testing.T) {
	t.Parallel()
	d := New(&testEnv{}, State{ID: "c", URL: "http://x.test/f.bin", Dir: t.TempDir(), Cookie: "sid=SECRETVALUE", Login: "user:PASSWORDVALUE", Size: -1,
		Links: map[string]*Link{"eth": {URL: "http://x.test/f.bin", Cookie: "sid=SECRETVALUE", Login: "user:PASSWORDVALUE", Status: LinkReady}}})
	b, err := json.Marshal(d.Summary())
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"SECRETVALUE", "PASSWORDVALUE"} {
		if strings.Contains(string(b), s) {
			t.Errorf("the Summary JSON holds %s", s)
		}
	}
}

// Hostile Link headers: unbalanced brackets, a huge list, a priority that
// overflows, protocol-relative and odd targets. Parsed without a panic; the
// download keeps at most MaxMirrors of them.
func TestDuplicatesSurvivesHostileLinkHeaders(t *testing.T) {
	t.Parallel()
	base, _ := url.Parse("https://a.example/pub/f.iso")
	var many []string
	for i := range 10000 {
		many = append(many, fmt.Sprintf("<https://m%d.example/f>; rel=duplicate; pri=%d", i, i))
	}
	for name, headers := range map[string][]string{
		"unbalanced":   {"<<<>>>; rel=duplicate", ">a<; rel=duplicate", "<", ">", "<https://x.example/f; rel=duplicate", "<>; rel=duplicate", "<<https://y.example/f>; rel=duplicate"},
		"pri overflow": {"<https://p.example/f>; rel=duplicate; pri=99999999999999999999999", "<https://q.example/f>; rel=duplicate; pri=-9223372036854775808"},
		"relative":     {"<//other.example/f>; rel=duplicate", "<\\\\host\\share\\f>; rel=duplicate", "<%zz>; rel=duplicate", "<javascript:alert(1)>; rel=duplicate", "<file:///c:/x>; rel=duplicate"},
		"many":         {strings.Join(many, ", ")},
		"many headers": many,
		"long":         {"<https://" + strings.Repeat("a", 1<<20) + ".example/f>; rel=duplicate"},
	} {
		got := duplicates(headers, base)
		for _, u := range got {
			if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
				t.Errorf("%s: %q is not http(s)", name, u)
			}
		}
		if name == "relative" && !strings.Contains(strings.Join(got, " "), "https://other.example/f") {
			t.Errorf("relative: %q, want the //other.example link resolved", got)
		}
		d := New(&testEnv{}, State{ID: "m", URL: base.String(), Dir: t.TempDir(), Size: -1})
		d.mu.Lock()
		d.addMirrorsLocked("eth", got)
		n := len(d.st.Mirrors)
		d.mu.Unlock()
		if n > MaxMirrors {
			t.Errorf("%s: %d mirrors kept, cap is %d", name, n, MaxMirrors)
		}
	}
}

// The hop from https to http is followed, but recorded: the card says the file
// came unencrypted.
func TestAnHTTPSLinkRedirectedToPlainHTTPIsMarked(t *testing.T) {
	t.Parallel()
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("x")) }))
	defer plain.Close()
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/stay" {
			w.Write([]byte("x"))
			return
		}
		http.Redirect(w, r, plain.URL+"/f", http.StatusFound)
	}))
	defer tlsSrv.Close()
	res, err := testHTTPProbe(context.Background(), tlsSrv.Client(), Link{URL: tlsSrv.URL + "/f"}, "")
	if err != nil || !res.plain {
		t.Fatalf("plain = %v, err %v: want the downgrade marked", res.plain, err)
	}
	if res, err := testHTTPProbe(context.Background(), tlsSrv.Client(), Link{URL: tlsSrv.URL + "/stay"}, ""); err != nil || res.plain {
		t.Errorf("plain = %v, err %v for a link that stayed on https", res.plain, err)
	}
	if res, err := testHTTPProbe(context.Background(), plain.Client(), Link{URL: plain.URL + "/f"}, ""); err != nil || res.plain {
		t.Errorf("plain = %v, err %v for an http link: nothing was downgraded", res.plain, err)
	}
	d := &Download{st: State{Links: map[string]*Link{"eth": {Status: LinkReady, PlainHTTP: true}}}}
	if !d.summaryLocked().PlainHTTP {
		t.Error("the summary does not carry the mark")
	}
}

// A chunk redirected to plain http marks its link even when the probe stayed
// on https: the file's bytes are what came unencrypted.
func TestAChunkRedirectedToPlainHTTPMarksItsLink(t *testing.T) {
	t.Parallel()
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("x")) }))
	defer plain.Close()
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, plain.URL+"/f", http.StatusFound)
	}))
	defer tlsSrv.Close()
	l := &Link{URL: tlsSrv.URL + "/f", Status: LinkReady}
	d := &Download{st: State{Links: map[string]*Link{"eth": l}}}
	body, err := fetcherFor(d, Iface{Client: tlsSrv.Client()}, *l).open(context.Background(), context.Background(), chunkRequest{size: -1})
	if err != nil {
		t.Fatal(err)
	}
	body.Close()
	if !l.PlainHTTP {
		t.Error("the link is not marked")
	}
}
