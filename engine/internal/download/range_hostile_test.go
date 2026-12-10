package download

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"downloadmanagersquared/engine/internal/netif"
)

// Hostile and hijacked HTTP answers (security test ticket 04): whatever a
// server or a captive portal sends, the saved file is the served file or there
// is no file, and nothing waits for ever or fills the disk.

// rawServer answers each request with h on a bare TCP conn, so a test controls
// every byte, a cut or a reset. h closes c to end the connection.
func rawServer(t *testing.T, h func(c net.Conn, r *http.Request)) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				br := bufio.NewReader(c)
				for {
					r, err := http.ReadRequest(br)
					if err != nil {
						return
					}
					h(c, r)
				}
			}()
		}
	}()
	return "http://" + ln.Addr().String()
}

// spanOf reads "bytes=a-b" of a request for a file of n bytes.
func spanOf(r *http.Request, n int) (a, b int, ranged bool) {
	if _, err := fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-%d", &a, &b); err != nil {
		return 0, n - 1, false
	}
	return a, min(b, n-1), true
}

// reply writes one answer; clen is the Content-Length it claims.
func reply(c net.Conn, status string, clen int, body []byte, hdr ...string) {
	var sb strings.Builder
	fmt.Fprintf(&sb, "HTTP/1.1 %s\r\nContent-Length: %d\r\n", status, clen)
	for _, h := range hdr {
		sb.WriteString(h + "\r\n")
	}
	sb.WriteString("\r\n")
	c.Write(append([]byte(sb.String()), body...))
}

const attach = `Content-Disposition: attachment; filename="x.bin"`

// honest answers a request correctly, with a range when asked for one.
func honest(c net.Conn, r *http.Request, data []byte, hdr ...string) {
	a, b, ranged := spanOf(r, len(data))
	hdr = append(hdr, attach, `ETag: "v1"`, "Accept-Ranges: bytes")
	if !ranged {
		reply(c, "200 OK", len(data), data, hdr...)
		return
	}
	hdr = append(hdr, fmt.Sprintf("Content-Range: bytes %d-%d/%d", a, b, len(data)))
	reply(c, "206 Partial Content", b-a+1, data[a:b+1], hdr...)
}

func isProbe(r *http.Request) bool { return r.Header.Get("Range") == "bytes=0-0" }

// settle waits until the download ends or the time is up, and says where it is.
func settle(d *Download, within time.Duration) Summary {
	end := time.Now().Add(within)
	for time.Now().Before(end) {
		switch s := d.Summary(); s.Status {
		case StatusCompleted, StatusFailed, StatusPaused:
			return s
		}
		time.Sleep(20 * time.Millisecond)
	}
	return d.Summary()
}

// hostileRun downloads url over conns connections and returns how it stands
// after at most within; the download is stopped when the test ends.
func hostileRun(t *testing.T, url string, conns int, within time.Duration, mod ...func(*State)) (*Download, Summary, string) {
	t.Helper()
	dir := t.TempDir()
	env := &testEnv{ifaces: []Iface{iface("eth", conns, 0)}, main: "eth", finished: make(chan struct{})}
	st := State{ID: "h", URL: url, Dir: dir, Size: -1}
	for _, m := range mod {
		m(&st)
	}
	d := New(env, st)
	d.Start()
	t.Cleanup(func() { d.Stop(StatusPaused) })
	return d, settle(d, within), dir
}

// saved is what the download left in dir besides its .part file.
func saved(t *testing.T, dir string) []string {
	t.Helper()
	es, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range es {
		if !strings.HasSuffix(e.Name(), partSuffix) {
			names = append(names, e.Name())
		}
	}
	return names
}

// rightOrNothing: a finished download holds the served bytes, an unfinished one no file.
func rightOrNothing(t *testing.T, s Summary, dir string, data []byte) {
	t.Helper()
	files := saved(t, dir)
	if s.Status == StatusCompleted {
		if len(files) != 1 {
			t.Fatalf("completed, files %v", files)
		}
		checkFile(t, filepath.Join(dir, files[0]), data)
		return
	}
	if len(files) != 0 {
		t.Fatalf("%s but %v was saved", s.Status, files)
	}
}

// A Content-Range for another start, a total that is out of range, a body
// that does not match its Content-Length, or more bytes than asked for never
// put a byte where it does not belong.
func TestHostileRangeAnswersNeverWriteWrongBytes(t *testing.T) {
	t.Parallel()
	data := randomData(2 << 20)
	for _, c := range []struct {
		name         string
		serve        func(c net.Conn, r *http.Request)
		wantComplete bool
		mayComplete  bool // the bytes are right whichever way it ends
	}{
		{"Content-Range starts before or after the asked start", func(c net.Conn, r *http.Request) {
			a, b, ranged := spanOf(r, len(data))
			if !ranged || isProbe(r) {
				honest(c, r, data)
				return
			}
			s := a + 1
			if a > 0 {
				s = a - 1
			}
			reply(c, "206 Partial Content", b-s+1, data[s:b+1], attach, `ETag: "v1"`, fmt.Sprintf("Content-Range: bytes %d-%d/%d", s, b, len(data)))
		}, false, false},
		{"Content-Length longer than the body, then closed", func(c net.Conn, r *http.Request) {
			a, b, ranged := spanOf(r, len(data))
			if !ranged || isProbe(r) {
				honest(c, r, data)
				return
			}
			reply(c, "206 Partial Content", b-a+1+100, data[a:b+1], attach, `ETag: "v1"`, fmt.Sprintf("Content-Range: bytes %d-%d/%d", a, b, len(data)))
			c.Close()
		}, false, true}, // the asked bytes all arrived before the missing ones
		{"Content-Length shorter than the body", func(c net.Conn, r *http.Request) {
			a, b, ranged := spanOf(r, len(data))
			if !ranged || isProbe(r) {
				honest(c, r, data)
				return
			}
			reply(c, "206 Partial Content", b-a+1-10, data[a:b+1], attach, `ETag: "v1"`, fmt.Sprintf("Content-Range: bytes %d-%d/%d", a, b, len(data)))
		}, false, true}, // each request is short and retried at once for the rest: it may end right, never wrong
		{"a 206 with more bytes than asked for, the rest being junk", func(c net.Conn, r *http.Request) {
			a, b, ranged := spanOf(r, len(data))
			if !ranged || isProbe(r) {
				honest(c, r, data)
				return
			}
			body := append(append([]byte{}, data[a:b+1]...), bytes.Repeat([]byte{0xFF}, 1<<20)...)
			reply(c, "206 Partial Content", len(body), body, attach, `ETag: "v1"`, fmt.Sprintf("Content-Range: bytes %d-%d/%d", a, b+len(body)-(b-a+1), len(data)))
		}, true, false},
		{"a negative total", func(c net.Conn, r *http.Request) {
			if isProbe(r) {
				reply(c, "206 Partial Content", 1, data[:1], attach, `ETag: "v1"`, "Content-Range: bytes 0-0/-5")
				return
			}
			reply(c, "200 OK", len(data), data, attach, `ETag: "v1"`)
		}, true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			url := rawServer(t, c.serve)
			_, s, dir := hostileRun(t, url+"/x.bin", 2, 4*time.Second)
			if c.wantComplete && s.Status != StatusCompleted {
				t.Fatalf("status %s: %s", s.Status, s.Error)
			}
			if !c.wantComplete && !c.mayComplete && s.Status == StatusCompleted {
				t.Fatalf("a download whose server lied was completed")
			}
			rightOrNothing(t, s, dir, data)
		})
	}
}

// A size that does not fit the disk is refused before the file is made, so
// nothing is truncated to it: the folder stays empty and the download pauses.
func TestHugeAdvertisedSizeIsRefusedBeforeTheFileExists(t *testing.T) {
	t.Parallel()
	for _, total := range []int64{1 << 62, 1<<63 - 1} {
		url := rawServer(t, func(c net.Conn, r *http.Request) {
			reply(c, "206 Partial Content", 1, []byte{0}, attach, `ETag: "v1"`, fmt.Sprintf("Content-Range: bytes 0-0/%d", total))
		})
		_, s, dir := hostileRun(t, url+"/x.bin", 2, 5*time.Second)
		if s.Status == StatusCompleted || s.Status == StatusRunning {
			t.Errorf("size %d: status %s", total, s.Status)
		}
		if es, _ := os.ReadDir(dir); len(es) != 0 {
			t.Errorf("size %d: the folder holds %d entries; the file was created before the space check", total, len(es))
		}
	}
}

// Ten MiB of headers per connection is where each connection fails, and the
// memory they take stays bounded (Go's transport limit, MaxResponseHeaderBytes).
func TestHeaderFloodStopsAtTheLimit(t *testing.T) {
	// not parallel: it measures the whole process's allocations
	var conns atomic.Int64
	url := rawServer(t, func(c net.Conn, r *http.Request) {
		conns.Add(1)
		c.Write([]byte("HTTP/1.1 206 Partial Content\r\n"))
		line := []byte("X-Flood: " + strings.Repeat("a", 4000) + "\r\n")
		for i := 0; i < 4000; i++ { // 16 MB, over the 10 MiB limit
			if _, err := c.Write(line); err != nil {
				break
			}
		}
		c.Close()
	})
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	const n = 4
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = testHTTPProbe(t.Context(), netif.NewHTTPClient((&net.Dialer{}).DialContext), Link{URL: url + "/x.bin"}, "")
		}()
	}
	wg.Wait()
	runtime.ReadMemStats(&after)
	for i, err := range errs {
		if err == nil || !strings.Contains(err.Error(), "headers exceeded") {
			t.Errorf("connection %d: %v, want the header limit", i, err)
		}
	}
	if grew := int64(after.HeapAlloc) - int64(before.HeapAlloc); grew > n*64<<20 {
		t.Errorf("heap grew by %d MiB for %d flooded connections", grew>>20, n)
	}
}

// A body that sends nothing for longer than the stall timeout is cut and asked
// for again after the backoff, not waited on for ever. (One that sends a byte
// within each timeout is not a stall: TestSlowTrickleIsNotAStall.)
func TestStalledBodyIsCutAndRetriedAfterBackoff(t *testing.T) {
	old := stallTimeout
	stallTimeout = 200 * time.Millisecond
	defer func() { stallTimeout = old }()
	data := randomData(64 << 10)
	var dataRequests atomic.Int64
	url := rawServer(t, func(c net.Conn, r *http.Request) {
		a, b, ranged := spanOf(r, len(data))
		if !ranged || isProbe(r) {
			honest(c, r, data)
			return
		}
		dataRequests.Add(1)
		reply(c, "206 Partial Content", b-a+1, nil, attach, `ETag: "v1"`, fmt.Sprintf("Content-Range: bytes %d-%d/%d", a, b, len(data)))
		for i := a; i <= b; i++ {
			time.Sleep(600 * time.Millisecond) // a byte per three timeouts
			if _, err := c.Write(data[i : i+1]); err != nil {
				return
			}
		}
	})
	_, s, dir := hostileRun(t, url+"/x.bin", 1, 3500*time.Millisecond)
	if s.Status == StatusCompleted {
		t.Fatal("completed through a body that never delivered")
	}
	// Cut at 0.2 s, then no new connection for 2 s: two or three requests in 3.5 s, not one a stall.
	if n := dataRequests.Load(); n < 2 || n > 3 {
		t.Errorf("%d data requests in 3.5 s, want 2 or 3 (cut, then the backoff)", n)
	}
	rightOrNothing(t, s, dir, data)
}

// Content-Encoding: gzip is not undone: the saved bytes are the served bytes.
func TestContentEncodingIsNotDecoded(t *testing.T) {
	t.Parallel()
	gz := append([]byte{0x1f, 0x8b, 8, 0, 0, 0, 0, 0, 0, 3}, randomData(100<<10)...) // not even valid gzip
	url := rawServer(t, func(c net.Conn, r *http.Request) {
		if ae := r.Header.Get("Accept-Encoding"); ae != "identity" {
			t.Errorf("Accept-Encoding %q, want identity", ae)
		}
		honest(c, r, gz, "Content-Encoding: gzip")
	})
	_, s, dir := hostileRun(t, url+"/x.bin", 2, 10*time.Second)
	if s.Status != StatusCompleted {
		t.Fatalf("status %s: %s", s.Status, s.Error)
	}
	checkFile(t, filepath.Join(dir, "x.bin"), gz)
}

// A 200 text/html with Content-Disposition: attachment is pinned as the file:
// it is saved under the name the server gave, as an .html the user asked for.
func TestAttachedHTMLIsSavedUnderTheGivenName(t *testing.T) {
	t.Parallel()
	page := []byte("<html>report</html>")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("Content-Disposition", `attachment; filename="report.html"`)
		w.Write(page)
	}))
	defer srv.Close()
	_, s, dir := hostileRun(t, srv.URL+"/get", 1, 10*time.Second)
	if s.Status != StatusCompleted {
		t.Fatalf("status %s: %s", s.Status, s.Error)
	}
	checkFile(t, filepath.Join(dir, "report.html"), page)
}

// A portal that answers 302 to its login page on one connection in three: the
// page never reaches the file. The file is the served one, or the link is
// given up; never mixed bytes.
func TestPortalRedirectOnOneConnectionNeverMixesBytes(t *testing.T) {
	t.Parallel()
	data := randomData(4 << 20)
	var n atomic.Int64
	portal := rawServer(t, func(c net.Conn, r *http.Request) {
		reply(c, "200 OK", 17, []byte("<html>login</html"), "Content-Type: text/html")
	})
	url := rawServer(t, func(c net.Conn, r *http.Request) {
		if !isProbe(r) && n.Add(1)%3 == 0 {
			reply(c, "302 Found", 0, nil, "Location: "+portal+"/login")
			return
		}
		honest(c, r, data)
	})
	_, s, dir := hostileRun(t, url+"/x.bin", 3, 15*time.Second)
	rightOrNothing(t, s, dir, data)
}

// A 206 whose bytes differ at the same length, size and ETag: a known digest
// fails the download; without one the file completes and nothing says it was
// checked (HashResult stays empty, no "match").
func TestSameSizeSameETagDifferentBytes(t *testing.T) {
	t.Parallel()
	data := randomData(1 << 20)
	bad := append([]byte{}, data...)
	bad[len(bad)/2] ^= 0xFF
	url := rawServer(t, func(c net.Conn, r *http.Request) { honest(c, r, bad) })
	sum := sha256.Sum256(data)
	_, s, dir := hostileRun(t, url+"/x.bin", 2, 10*time.Second, func(st *State) { st.SHA256 = hex.EncodeToString(sum[:]) })
	if s.Status != StatusFailed || !strings.Contains(s.Error, "does not match") {
		t.Errorf("with the digest: %s %q, want failed, does not match", s.Status, s.Error)
	}
	_ = dir
	d, s, _ := hostileRun(t, url+"/x.bin", 2, 10*time.Second)
	if s.Status != StatusCompleted {
		t.Fatalf("without a digest: %s %q", s.Status, s.Error)
	}
	if got := d.State().HashResult; got != "" {
		t.Errorf("without a digest HashResult is %q: the file must not claim to be checked", got)
	}
}

// An HTTPS server with a certificate for another name fails; there is no way on.
func TestHTTPSCertificateForAnotherNameFails(t *testing.T) {
	t.Parallel()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("x")) }))
	defer srv.Close()
	port := srv.Listener.Addr().(*net.TCPAddr).Port
	// The client trusts the certificate; it is for 127.0.0.1 and example.com, not "localhost".
	trusting := srv.Client()
	env := &testEnv{ifaces: []Iface{{ID: "eth", Conns: 1, Client: trusting}}, main: "eth", finished: make(chan struct{})}
	d := New(env, State{ID: "tls", URL: fmt.Sprintf("https://localhost:%d/x.bin", port), Dir: t.TempDir(), Size: -1})
	d.Start()
	defer d.Stop(StatusPaused)
	s := settle(d, 5*time.Second)
	if s.Status == StatusCompleted {
		t.Fatal("downloaded from a server whose certificate is for another name")
	}
	l := d.Summary().Links["eth"]
	if l.Status != LinkFailed && l.Status != LinkRetrying {
		t.Errorf("link %s %q", l.Status, l.Error)
	}
	if l.Error == "" || (!strings.Contains(l.Error, "certificate") && !strings.Contains(l.Error, "localhost")) {
		t.Errorf("link error %q does not name the certificate", l.Error)
	}
}

// A reset after the headers of every third range: the parts are fetched again
// and the file matches.
func TestResetAfterHeadersResumes(t *testing.T) {
	t.Parallel()
	data := randomData(4 << 20)
	var n atomic.Int64
	url := rawServer(t, func(c net.Conn, r *http.Request) {
		a, b, ranged := spanOf(r, len(data))
		if !ranged || isProbe(r) || n.Add(1)%3 != 0 {
			honest(c, r, data)
			return
		}
		reply(c, "206 Partial Content", b-a+1, nil, attach, `ETag: "v1"`, fmt.Sprintf("Content-Range: bytes %d-%d/%d", a, b, len(data)))
		c.(*net.TCPConn).SetLinger(0) // close sends RST
		c.Close()
	})
	_, s, dir := hostileRun(t, url+"/x.bin", 3, 40*time.Second)
	if s.Status != StatusCompleted {
		t.Fatalf("status %s: %s", s.Status, s.Error)
	}
	checkFile(t, filepath.Join(dir, "x.bin"), data)
}

// A network that blocks 443 and lets 80 through does not turn an https link
// into an http one: no connection to port 80 is made.
func TestHTTPSLinkNeverFallsBackToHTTP(t *testing.T) {
	t.Parallel()
	var got443, got80 atomic.Int64
	client := netif.NewHTTPClient(func(ctx context.Context, network, addr string) (net.Conn, error) {
		switch {
		case strings.HasSuffix(addr, ":443"):
			got443.Add(1)
			return nil, fmt.Errorf("connection refused")
		case strings.HasSuffix(addr, ":80"):
			got80.Add(1)
		}
		return nil, fmt.Errorf("unexpected dial %s", addr)
	})
	env := &testEnv{ifaces: []Iface{{ID: "eth", Conns: 1, Client: client}}, main: "eth", finished: make(chan struct{})}
	d := New(env, State{ID: "fb", URL: "https://files.test/x.bin", Dir: t.TempDir(), Size: -1})
	d.Start()
	defer d.Stop(StatusPaused)
	time.Sleep(1500 * time.Millisecond)
	if got443.Load() == 0 {
		t.Fatal("the https link was not tried")
	}
	if got80.Load() != 0 {
		t.Errorf("%d connections to port 80 for an https link", got80.Load())
	}
}
