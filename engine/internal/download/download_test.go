package download

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"downloadmanagersquared/engine/internal/paths"
)

// tagTransport stands in for an interface: it marks each request with the
// interface it "left" through and can slow the response down.
type tagTransport struct {
	tag     string
	delayKB time.Duration // pause per 64 KiB read
}

func (t tagTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("X-Iface", t.tag)
	resp, err := http.DefaultTransport.RoundTrip(r)
	if err == nil && t.delayKB > 0 {
		resp.Body = slowBody{resp.Body, t.delayKB}
	}
	return resp, err
}

type slowBody struct {
	io.ReadCloser
	d time.Duration
}

func (s slowBody) Read(p []byte) (int, error) {
	if len(p) > 64<<10 {
		p = p[:64<<10]
	}
	time.Sleep(s.d)
	return s.ReadCloser.Read(p)
}

type testEnv struct {
	mu       sync.Mutex
	ifaces   []Iface
	main     string
	asked    atomic.Value // the VPN mode Paths was last asked for
	resolve  func(id, iface, page string)
	finished chan struct{}
	keeping  string // the archiveKeeping setting; "" is KeepFree, as the tests before it expect
}

func (e *testEnv) Paths(m paths.Mode) []Iface {
	e.asked.Store(m)
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []Iface // the main path first
	for _, i := range e.ifaces {
		if i.ID == e.main {
			out = append([]Iface{i}, out...)
		} else {
			out = append(out, i)
		}
	}
	return out
}

func (e *testEnv) ETAWindow() time.Duration { return 10 * time.Second }
func (e *testEnv) Changed(*Download)        {}
func (e *testEnv) ArchiveKeeping() string   { return cmp.Or(e.keeping, KeepFree) }
func (e *testEnv) SFTPStore() *SFTPStore    { return SFTP }
func (e *testEnv) Save(*Download) error     { return nil }
func (e *testEnv) Finished(*Download)       { close(e.finished) }
func (e *testEnv) RequestResolve(id, iface, page, browser string) {
	if e.resolve != nil {
		e.resolve(id, iface, page)
	}
}

func iface(tag string, conns int, delay time.Duration) Iface {
	return Iface{ID: tag, Conns: conns, Client: &http.Client{Transport: tagTransport{tag, delay}}}
}

func randomData(n int) []byte {
	b := make([]byte, n)
	rand.New(rand.NewSource(1)).Read(b)
	return b
}

// fileServer serves data at /file/<iface> and only to that interface,
// like a hoster that binds each generated link to one IP.
func fileServer(t *testing.T, data []byte, bytesBy map[string]*atomic.Int64) *httptest.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("/page", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		io.WriteString(w, "<html>landing page</html>")
	})
	mux.HandleFunc("/file/", func(w http.ResponseWriter, r *http.Request) {
		owner := strings.TrimPrefix(r.URL.Path, "/file/")
		if owner != "any" && owner != r.Header.Get("X-Iface") {
			http.Error(w, "link bound to another IP", http.StatusForbidden)
			return
		}
		if c := bytesBy[r.Header.Get("X-Iface")]; c != nil && r.Header.Get("Range") != "bytes=0-0" {
			w = countingWriter{w, c}
		}
		w.Header().Set("Content-Disposition", `attachment; filename="big.bin"`)
		http.ServeContent(w, r, "big.bin", time.Time{}, bytes.NewReader(data))
	})
	return httptest.NewServer(mux)
}

type countingWriter struct {
	http.ResponseWriter
	n *atomic.Int64
}

func (c countingWriter) Write(p []byte) (int, error) {
	n, err := c.ResponseWriter.Write(p)
	c.n.Add(int64(n))
	return n, err
}

func runToEnd(t *testing.T, env *testEnv, st State) *Download {
	t.Helper()
	env.finished = make(chan struct{})
	d := New(env, st)
	d.Start()
	select {
	case <-env.finished:
	case <-time.After(60 * time.Second):
		t.Fatalf("download did not finish: %+v", d.Summary())
	}
	return d
}

func checkFile(t *testing.T, path string, want []byte) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("file content differs (got %d bytes, want %d)", len(got), len(want))
	}
}

func TestSplitAcrossInterfacesWithIPBoundLinks(t *testing.T) {
	t.Parallel()
	data := randomData(64 << 20)
	counts := map[string]*atomic.Int64{"eth": {}, "wifi": {}}
	srv := fileServer(t, data, counts)
	defer srv.Close()
	dir := t.TempDir()

	var resolveMu sync.Mutex
	var resolved []string
	env := &testEnv{
		// eth ~4x faster than wifi (per-read delays slow each connection)
		ifaces: []Iface{iface("eth", 4, 8*time.Millisecond), iface("wifi", 2, 16*time.Millisecond)},
		main:   "eth",
	}
	var d *Download
	env.resolve = func(id, ifc, page string) {
		// What the browser extension does: open the page via that interface, report its link.
		resolveMu.Lock()
		resolved = append(resolved, ifc)
		resolveMu.Unlock()
		if page != srv.URL+"/page" {
			t.Errorf("resolve got page %q", page)
		}
		time.Sleep(100 * time.Millisecond)
		d.SetResolved(ifc, srv.URL+"/file/"+ifc, "", page)
	}
	sum := sha256.Sum256(data)
	st := State{
		ID: "t1", URL: srv.URL + "/file/eth", PageURL: srv.URL + "/page", Dir: dir,
		Size: -1, Status: StatusQueued, SHA256: hex.EncodeToString(sum[:]),
	}
	env.finished = make(chan struct{})
	d = New(env, st)
	d.Start()
	select {
	case <-env.finished:
	case <-time.After(60 * time.Second):
		t.Fatalf("timeout: %+v", d.Summary())
	}

	s := d.Summary()
	if s.Status != StatusCompleted {
		t.Fatalf("status %s: %s", s.Status, s.Error)
	}
	checkFile(t, filepath.Join(dir, "big.bin"), data)
	if len(resolved) != 1 || resolved[0] != "wifi" {
		t.Errorf("expected exactly one resolve for wifi, got %v", resolved)
	}
	eth, wifi := counts["eth"].Load(), counts["wifi"].Load()
	t.Logf("eth sent %d MiB, wifi sent %d MiB", eth>>20, wifi>>20)
	if wifi == 0 || eth == 0 {
		t.Errorf("both interfaces should carry data (eth=%d wifi=%d)", eth, wifi)
	}
	if eth <= wifi {
		t.Errorf("the faster interface should carry more (eth=%d wifi=%d)", eth, wifi)
	}
	// Splits cut connections short, so a little in-flight data is wasted, but not much.
	if waste := eth + wifi - int64(len(data)); waste > int64(len(data))/5 {
		t.Errorf("too much data transferred twice: %d MiB extra", waste>>20)
	}
}

func TestMismatchedLinkIsExcluded(t *testing.T) {
	t.Parallel()
	data := randomData(8 << 20)
	other := randomData(9 << 20)
	srv := fileServer(t, data, nil)
	defer srv.Close()
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Disposition", `attachment; filename="big.bin"`)
		http.ServeContent(w, r, "big.bin", time.Time{}, bytes.NewReader(other))
	})
	wrong := httptest.NewServer(mux)
	defer wrong.Close()

	dir := t.TempDir()
	env := &testEnv{ifaces: []Iface{iface("eth", 2, 0), iface("wifi", 2, 0)}, main: "eth"}
	var d *Download
	env.resolve = func(id, ifc, page string) { d.SetResolved(ifc, wrong.URL+"/x", "", "") }
	env.finished = make(chan struct{})
	d = New(env, State{ID: "t2", URL: srv.URL + "/file/eth", PageURL: srv.URL + "/page", Dir: dir, Size: -1})
	d.Start()
	select {
	case <-env.finished:
	case <-time.After(30 * time.Second):
		t.Fatalf("timeout: %+v", d.Summary())
	}
	s := d.Summary()
	if s.Status != StatusCompleted {
		t.Fatalf("status %s: %s", s.Status, s.Error)
	}
	if s.Links["wifi"].Status != LinkMismatch {
		t.Errorf("wifi link should be a mismatch, got %+v", s.Links["wifi"])
	}
	checkFile(t, filepath.Join(dir, "big.bin"), data)
}

func TestNoRangeUsesMainOnly(t *testing.T) {
	t.Parallel()
	data := randomData(3 << 20)
	var served sync.Map
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "3145728")
		if r.Header.Get("Range") == "" {
			served.Store(r.Header.Get("X-Iface"), true)
		}
		w.Write(data) // ignores Range
	}))
	defer srv.Close()
	dir := t.TempDir()
	env := &testEnv{ifaces: []Iface{iface("eth", 4, 0), iface("wifi", 4, 0)}, main: "wifi"}
	d := runToEnd(t, env, State{ID: "t3", URL: srv.URL + "/thing.iso", Dir: dir, Size: -1})
	s := d.Summary()
	if s.Status != StatusCompleted || s.RangeOK {
		t.Fatalf("status %s rangeOk %v: %s", s.Status, s.RangeOK, s.Error)
	}
	if _, ok := served.Load("eth"); ok {
		t.Errorf("non-main interface downloaded the file")
	}
	if _, ok := served.Load("wifi"); !ok {
		t.Errorf("main interface did not download the file")
	}
	checkFile(t, filepath.Join(dir, "thing.iso"), data)
	checkMarked(t, filepath.Join(dir, "thing.iso"), srv.URL+"/thing.iso")
}

// checkMarked: path carries the Mark of the Web, with host as its HostUrl.
func checkMarked(t *testing.T, path, host string) {
	t.Helper()
	b, err := os.ReadFile(path + ":Zone.Identifier")
	if err != nil {
		t.Fatalf("no Mark of the Web on %s: %v", filepath.Base(path), err)
	}
	if s := string(b); !strings.Contains(s, "ZoneId=3\r\n") || !strings.Contains(s, "HostUrl="+host+"\r\n") {
		t.Fatalf("Mark of the Web on %s is %q, want ZoneId=3 and HostUrl=%s", filepath.Base(path), s, host)
	}
}

func TestUnknownSizeEndsWithTheResponse(t *testing.T) {
	t.Parallel()
	data := randomData(3<<20 + 123)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Flushing before the end means no Content-Length: the size is unknown until EOF.
		for b := data; len(b) > 0; {
			n := min(len(b), 64<<10)
			w.Write(b[:n])
			w.(http.Flusher).Flush()
			b = b[n:]
		}
	}))
	defer srv.Close()
	dir := t.TempDir()
	env := &testEnv{ifaces: []Iface{iface("eth", 4, 0)}, main: "eth"}
	d := runToEnd(t, env, State{ID: "t9", URL: srv.URL + "/stream.bin", Dir: dir, Size: -1})
	if s := d.Summary(); s.Status != StatusCompleted || s.RangeOK || s.Size != int64(len(data)) || s.Done != int64(len(data)) {
		t.Fatalf("status %s rangeOk %v size %d done %d: %s", s.Status, s.RangeOK, s.Size, s.Done, s.Error)
	}
	checkFile(t, filepath.Join(dir, "stream.bin"), data)
}

// A chunked body cut off before its last chunk is a dropped connection, not
// the end of the file: the first answer is cut short, the retry gets it all.
func TestCutOffChunkedBodyIsRetriedNotSaved(t *testing.T) {
	t.Parallel()
	data := randomData(3<<20 + 123)
	var cut atomic.Bool // the probe asks for a Range; the first body request is the one that gets cut
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") != "" || !cut.CompareAndSwap(false, true) {
			for b := data; len(b) > 0; {
				n := min(len(b), 64<<10)
				w.Write(b[:n])
				w.(http.Flusher).Flush()
				b = b[n:]
			}
			return
		}
		conn, buf, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		buf.WriteString("HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n")
		for b := data[:1<<20]; len(b) > 0; b = b[64<<10:] {
			fmt.Fprintf(buf, "%x\r\n", 64<<10)
			buf.Write(b[:64<<10])
			buf.WriteString("\r\n")
		}
		buf.Flush() // no terminating 0 chunk: the socket just closes
	}))
	defer srv.Close()
	dir := t.TempDir()
	env := &testEnv{ifaces: []Iface{iface("eth", 4, 0)}, main: "eth"}
	d := runToEnd(t, env, State{ID: "t10", URL: srv.URL + "/cut.bin", Dir: dir, Size: -1})
	if s := d.Summary(); s.Status != StatusCompleted {
		t.Fatalf("status %s: %s", s.Status, s.Error)
	}
	if !cut.Load() {
		t.Fatal("the cut-off body was taken as the whole file, not retried")
	}
	checkFile(t, filepath.Join(dir, "cut.bin"), data)
}

// A line slower than a buffer per stall timeout still delivers data, so it is
// not a stall: the timer follows each read, not each full buffer.
func TestSlowTrickleIsNotAStall(t *testing.T) {
	old := stallTimeout
	stallTimeout = 300 * time.Millisecond
	defer func() { stallTimeout = old }()
	data := randomData(20 << 10)
	var requests atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Length", "20480")
		for b := data; len(b) > 0; b = b[1<<10:] { // 20 reads, 50 ms apart: a second in all
			w.Write(b[:1<<10])
			w.(http.Flusher).Flush()
			time.Sleep(50 * time.Millisecond)
		}
	}))
	defer srv.Close()
	dir := t.TempDir()
	env := &testEnv{ifaces: []Iface{iface("eth", 1, 0)}, main: "eth"}
	d := runToEnd(t, env, State{ID: "trickle", URL: srv.URL + "/slow.bin", Dir: dir, Size: -1})
	if s := d.Summary(); s.Status != StatusCompleted {
		t.Fatalf("status %s: %s", s.Status, s.Error)
	}
	checkFile(t, filepath.Join(dir, "slow.bin"), data)
}

// An .html file the server sends as an attachment is the download, not a landing page.
func TestAttachedHTMLIsNotALandingPage(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		if r.URL.Path == "/report" {
			w.Header().Set("Content-Disposition", `attachment; filename="x.html"`)
		}
		io.WriteString(w, "<html>report</html>")
	}))
	defer srv.Close()
	for path, wantPage := range map[string]bool{"/report": false, "/page": true} {
		res, err := testHTTPProbe(context.Background(), srv.Client(), Link{URL: srv.URL + path}, "")
		if err != nil || res.isPage != wantPage {
			t.Errorf("%s: isPage %v (err %v), want %v", path, res.isPage, err, wantPage)
		}
	}
}

// A failed write must stop the download as failed, with the bytes not counted as written.
func TestFailedWriteFailsTheDownload(t *testing.T) {
	t.Parallel()
	data := randomData(32 << 20)
	srv := fileServer(t, data, nil)
	defer srv.Close()
	env := &testEnv{ifaces: []Iface{iface("any", 2, 5*time.Millisecond)}, main: "any", finished: make(chan struct{})}
	d := New(env, State{ID: "wf", URL: srv.URL + "/file/any", Dir: t.TempDir(), Size: -1})
	d.Start()
	waitSummary(t, d, func(s Summary) bool { return s.Done > 0 }, "some bytes")
	d.mu.Lock()
	d.file.Close() // every write from here on fails
	d.mu.Unlock()
	waitSummary(t, d, func(s Summary) bool { return s.Status == StatusFailed }, "the download to fail")
	s := d.Summary()
	if !strings.Contains(s.Error, "Writing to disk failed") || s.Done >= int64(len(data)) {
		t.Fatalf("error %q, done %d of %d", s.Error, s.Done, len(data))
	}
}

// Free space below diskReserve pauses a running download instead of filling the drive.
func TestDiskAlmostFullPauses(t *testing.T) {
	data := randomData(8 << 20)
	srv := fileServer(t, data, nil)
	defer srv.Close()
	was, calls := freeSpace, 0
	freeSpace = func(string) (int64, error) { // room to allocate, then almost none
		if calls++; calls == 1 {
			return 1 << 40, nil
		}
		return diskReserve - 1, nil
	}
	defer func() { freeSpace = was }()
	env := &testEnv{ifaces: []Iface{iface("any", 2, 5*time.Millisecond)}, main: "any", finished: make(chan struct{})}
	d := New(env, State{ID: "df", URL: srv.URL + "/file/any", Dir: t.TempDir(), Size: -1})
	d.Start()
	waitSummary(t, d, func(s Summary) bool { return s.Status == StatusPaused }, "a pause")
	if s := d.Summary(); !strings.Contains(s.Error, "is almost full") {
		t.Fatalf("paused with %q", s.Error)
	}
}

func TestPauseAndResume(t *testing.T) {
	t.Parallel()
	data := randomData(24 << 20)
	srv := fileServer(t, data, nil)
	defer srv.Close()
	dir := t.TempDir()
	env := &testEnv{ifaces: []Iface{iface("any", 3, 3*time.Millisecond)}, main: "any", finished: make(chan struct{})}
	d := New(env, State{ID: "t4", URL: srv.URL + "/file/any", Dir: dir, Size: -1})
	d.Start()
	for d.Summary().Done < 4<<20 {
		time.Sleep(50 * time.Millisecond)
	}
	d.Stop(StatusPaused)
	st := d.State()
	if st.Status != StatusPaused || len(st.Remaining) == 0 {
		t.Fatalf("after pause: status %s, remaining %v", st.Status, st.Remaining)
	}

	// Simulate an engine restart: a fresh Download from the saved state.
	env.ifaces = []Iface{iface("any", 3, 0)}
	st.Status = StatusQueued
	d2 := runToEnd(t, env, st)
	if s := d2.Summary(); s.Status != StatusCompleted {
		t.Fatalf("status %s: %s", s.Status, s.Error)
	}
	checkFile(t, filepath.Join(dir, "big.bin"), data)
}

// A server that refuses connections beyond a per-IP limit with 403 must not
// make the engine throw the link away while other connections still work.
func TestConnectionLimit403IsNotExpiry(t *testing.T) {
	t.Parallel()
	data := randomData(32 << 20)
	var open atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if open.Add(1) > 2 {
			open.Add(-1)
			http.Error(w, "too many connections", http.StatusForbidden)
			return
		}
		defer open.Add(-1)
		http.ServeContent(w, r, "big.bin", time.Time{}, bytes.NewReader(data))
	}))
	defer srv.Close()
	dir := t.TempDir()
	env := &testEnv{ifaces: []Iface{iface("eth", 6, 4*time.Millisecond)}, main: "eth"}
	resolves := 0
	env.resolve = func(string, string, string) { resolves++ }
	d := runToEnd(t, env, State{ID: "t5", URL: srv.URL + "/big.bin", PageURL: srv.URL + "/page", Dir: dir, Size: -1})
	if s := d.Summary(); s.Status != StatusCompleted {
		t.Fatalf("status %s: %s", s.Status, s.Error)
	}
	if resolves != 0 {
		t.Errorf("asked the browser for a new link %d times; a connection limit is not an expired link", resolves)
	}
	checkFile(t, filepath.Join(dir, "big.bin"), data)
}

// When extra connections get 429, the ones already working must keep going.
func TestPushBackKeepsWorkingConnections(t *testing.T) {
	t.Parallel()
	data := randomData(32 << 20)
	var open atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if open.Add(1) > 2 {
			open.Add(-1)
			w.Header().Set("Retry-After", "600")
			http.Error(w, "slow down", http.StatusTooManyRequests)
			return
		}
		defer open.Add(-1)
		http.ServeContent(w, r, "big.bin", time.Time{}, bytes.NewReader(data))
	}))
	defer srv.Close()
	dir := t.TempDir()
	env := &testEnv{ifaces: []Iface{iface("eth", 4, 2*time.Millisecond)}, main: "eth"}
	start := time.Now()
	d := runToEnd(t, env, State{ID: "t6", URL: srv.URL + "/big.bin", Dir: dir, Size: -1})
	if s := d.Summary(); s.Status != StatusCompleted {
		t.Fatalf("status %s: %s", s.Status, s.Error)
	}
	if el := time.Since(start); el > 30*time.Second {
		t.Errorf("took %v: working connections waited out the 600s Retry-After", el)
	}
	checkFile(t, filepath.Join(dir, "big.bin"), data)
}

// htmlForOtherIPs serves the file only to the interface named in the path and an
// HTML error page (status 200) to every other one, like many hosters do.
func htmlForOtherIPs(data []byte) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/page" || strings.TrimPrefix(r.URL.Path, "/file/") != r.Header.Get("X-Iface") {
			w.Header().Set("Content-Type", "text/html")
			io.WriteString(w, "<html>not for your IP</html>")
			return
		}
		http.ServeContent(w, r, "big.bin", time.Time{}, bytes.NewReader(data))
	}))
}

// The case from real use: the browser handed over the file link but no landing
// page. Wi-Fi gets an HTML error page for Ethernet's link. That must not make the
// file link the "landing page"; Wi-Fi waits until a landing page is set. Ethernet
// is slow enough that the download is still running when that happens (a
// download that ends first stops its probes).
func TestHTMLErrorPageDoesNotMakeFileLinkTheLandingPage(t *testing.T) {
	t.Parallel()
	data := randomData(16 << 20)
	srv := htmlForOtherIPs(data)
	defer srv.Close()
	env := &testEnv{ifaces: []Iface{iface("eth", 2, 10*time.Millisecond), iface("wifi", 2, 2*time.Millisecond)}, main: "eth"}
	var mu sync.Mutex
	var pages []string
	var d *Download
	env.resolve = func(id, ifc, page string) {
		mu.Lock()
		pages = append(pages, page)
		mu.Unlock()
		d.SetResolved(ifc, srv.URL+"/file/"+ifc, "", page)
	}
	env.finished = make(chan struct{})
	d = New(env, State{ID: "t7", URL: srv.URL + "/file/eth", Dir: t.TempDir(), Size: -1})
	d.Start()

	deadline := time.Now().Add(10 * time.Second)
	for d.Summary().Links["wifi"].Status != LinkNeedsPage && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if d.Summary().Links["wifi"].Status != LinkNeedsPage {
		t.Fatalf("wifi should wait for a landing page, got %+v", d.Summary().Links["wifi"])
	}
	mu.Lock()
	if len(pages) != 0 {
		t.Fatalf("resolved with page(s) %v before a landing page was known", pages)
	}
	mu.Unlock()

	d.SetPageURL(srv.URL + "/page")
	select {
	case <-env.finished:
	case <-time.After(30 * time.Second):
		t.Fatalf("timeout: %+v", d.Summary())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(pages) != 1 || pages[0] != srv.URL+"/page" {
		t.Errorf("wifi should resolve once via the landing page, got %v", pages)
	}
	if s := d.Summary(); s.Status != StatusCompleted || !s.Links["wifi"].Resolved {
		t.Errorf("status %s, wifi %+v", s.Status, s.Links["wifi"])
	}
}

// A landing page given as the download link (every connection gets HTML) is
// recognized as the landing page and every connection resolves from it.
func TestLandingPageAsLinkResolvesEverywhere(t *testing.T) {
	t.Parallel()
	data := randomData(8 << 20)
	srv := htmlForOtherIPs(data)
	defer srv.Close()
	env := &testEnv{ifaces: []Iface{iface("eth", 2, 0), iface("wifi", 2, 0)}, main: "eth"}
	var mu sync.Mutex
	got := map[string]string{}
	var d *Download
	env.resolve = func(id, ifc, page string) {
		mu.Lock()
		got[ifc] = page
		mu.Unlock()
		d.SetResolved(ifc, srv.URL+"/file/"+ifc, "", page)
	}
	env.finished = make(chan struct{})
	d = New(env, State{ID: "t8", URL: srv.URL + "/page", Dir: t.TempDir(), Size: -1})
	d.Start()
	select {
	case <-env.finished:
	case <-time.After(30 * time.Second):
		t.Fatalf("timeout: %+v", d.Summary())
	}
	mu.Lock()
	defer mu.Unlock()
	if got["eth"] != srv.URL+"/page" || got["wifi"] != srv.URL+"/page" {
		t.Errorf("both connections should resolve from the page, got %v", got)
	}
	if s := d.Summary(); s.Status != StatusCompleted {
		t.Errorf("status %s: %s", s.Status, s.Error)
	}
}

// Ethernet is still answering for the source URL. Until it has, nobody knows
// whether the link is the file or a landing page, so Wi-Fi's link waits (pending,
// not failed) instead of probing the same URL too.
func TestUndecidedWebPageIsStillProbing(t *testing.T) {
	t.Parallel()
	data := randomData(4 << 20)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Iface") != "eth" {
			w.Header().Set("Content-Type", "text/html")
			io.WriteString(w, "<html>not for your IP</html>")
			return
		}
		time.Sleep(time.Second)
		http.ServeContent(w, r, "big.bin", time.Time{}, bytes.NewReader(data))
	}))
	defer srv.Close()
	env := &testEnv{ifaces: []Iface{iface("eth", 2, 0), iface("wifi", 2, 0)}, main: "eth"}
	env.finished = make(chan struct{})
	d := New(env, State{ID: "t9", URL: srv.URL + "/file", Dir: t.TempDir(), Size: -1})
	d.Start()

	time.Sleep(600 * time.Millisecond)
	if l := d.Summary().Links["wifi"]; l.Status != LinkPending {
		t.Errorf("before Ethernet answered, wifi is %+v, want pending", l)
	}
	select {
	case <-env.finished:
	case <-time.After(30 * time.Second):
		t.Fatalf("timeout: %+v", d.Summary())
	}
	if l := d.Summary().Links["wifi"]; l.Status != LinkNeedsPage {
		t.Errorf("once Ethernet got the file, wifi is %+v, want needs-page", l)
	}
}

// Every interface needs its own link and the browser can't get one: there is
// nothing left to try, so the download pauses. Resuming tries again.
func TestPausesWhenNoInterfaceCanReachTheFile(t *testing.T) {
	t.Parallel()
	srv := htmlForOtherIPs(randomData(1 << 20))
	defer srv.Close()
	env := &testEnv{ifaces: []Iface{iface("eth", 2, 0), iface("wifi", 2, 0)}, main: "eth"}
	var resolves atomic.Int32
	var d *Download
	env.resolve = func(id, ifc, page string) {
		resolves.Add(1)
		d.ResolveFailed(ifc, "no download button found")
	}
	d = New(env, State{ID: "t10", URL: srv.URL + "/file", PageURL: srv.URL + "/page", Dir: t.TempDir(), Size: -1})
	waitPaused := func() {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for (d.Running() || d.Status() != StatusPaused) && time.Now().Before(deadline) {
			time.Sleep(50 * time.Millisecond)
		}
		if s := d.Summary(); s.Status != StatusPaused || !strings.Contains(s.Error, "no connection can reach the file") {
			t.Fatalf("status %s (%q), want paused because no connection can reach the file", s.Status, s.Error)
		}
	}
	d.Start()
	waitPaused()
	if n := resolves.Load(); n != 2 {
		t.Fatalf("%d resolves, want one per interface", n)
	}
	d.Start()
	waitPaused()
	if n := resolves.Load(); n != 4 {
		t.Fatalf("%d resolves after resuming, want each interface tried again", n)
	}
	// Retry on a download that paused itself resumes it; on one paused by hand, not.
	if !d.RetryLink("eth") {
		t.Error("Retry on a download that paused itself should resume it")
	}
	d.Start()
	d.Stop(StatusPaused)
	if d.RetryLink("eth") {
		t.Error("Retry on a download paused by hand should leave it paused")
	}
}

// A hotel Wi-Fi serves something else and answers first. The main interface's
// answer still decides what the file is, so Wi-Fi is the mismatch.
func TestMainInterfaceDecidesWhatTheFileIs(t *testing.T) {
	t.Parallel()
	data := randomData(4 << 20)
	wrong := randomData(1 << 20)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Iface") == "wifi" {
			http.ServeContent(w, r, "portal.bin", time.Time{}, bytes.NewReader(wrong))
			return
		}
		if r.Header.Get("Range") == "bytes=0-0" {
			time.Sleep(300 * time.Millisecond)
		}
		http.ServeContent(w, r, "big.bin", time.Time{}, bytes.NewReader(data))
	}))
	defer srv.Close()
	dir := t.TempDir()
	env := &testEnv{ifaces: []Iface{iface("eth", 2, 0), iface("wifi", 2, 0)}, main: "eth"}
	d := runToEnd(t, env, State{ID: "t11", URL: srv.URL + "/big.bin", Filename: "big.bin", Dir: dir, Size: -1})
	s := d.Summary()
	if s.Status != StatusCompleted {
		t.Fatalf("status %s: %s", s.Status, s.Error)
	}
	if s.Links["wifi"].Status != LinkMismatch || s.Links["eth"].Status != LinkReady {
		t.Errorf("eth %+v, wifi %+v: wifi should be the mismatch", s.Links["eth"], s.Links["wifi"])
	}
	checkFile(t, filepath.Join(dir, "big.bin"), data)
}

// waitFinished is runToEnd for a download that is already started, with a deadline.
func waitFinished(t *testing.T, env *testEnv, d *Download, within time.Duration) {
	t.Helper()
	select {
	case <-env.finished:
	case <-time.After(within):
		t.Fatalf("download did not finish within %v: %+v", within, d.Summary())
	}
}

// A busy server during the probe says when to come back; the link waits that
// long, not a minute, and it costs none of its five tries.
func TestBusyServerDuringProbeIsWaitedOut(t *testing.T) {
	t.Parallel()
	data := randomData(2 << 20)
	var probes atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") == "bytes=0-0" && probes.Add(1) == 1 {
			w.Header().Set("Retry-After", "1")
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(http.StatusServiceUnavailable)
			io.WriteString(w, "<html>busy</html>")
			return
		}
		http.ServeContent(w, r, "big.bin", time.Time{}, bytes.NewReader(data))
	}))
	defer srv.Close()
	dir := t.TempDir()
	env := &testEnv{ifaces: []Iface{iface("eth", 2, 0)}, main: "eth", finished: make(chan struct{})}
	d := New(env, State{ID: "t12", URL: srv.URL + "/big.bin", Dir: dir, Size: -1})
	d.Start()
	deadline := time.Now().Add(900 * time.Millisecond)
	for !d.Summary().Links["eth"].busy && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if l := d.Summary().Links["eth"]; !l.busy || l.allowed != 1 || l.Status != LinkRetrying {
		t.Errorf("during the server's pause eth is %+v, want busy, retrying, 1 connection allowed", l)
	}
	waitFinished(t, env, d, 15*time.Second)
	if s := d.Summary(); s.Status != StatusCompleted {
		t.Fatalf("status %s: %s", s.Status, s.Error)
	}
	if n := d.State().Links["eth"].HTTPErrors; n != 0 {
		t.Errorf("push-back counted as %d tries", n)
	}
	checkFile(t, filepath.Join(dir, "big.bin"), data)
}

// One HTTP error on one connection is a blip: the interface carries on.
func TestOneHTTPErrorDoesNotStopTheInterface(t *testing.T) {
	t.Parallel()
	data := randomData(16 << 20)
	var failed atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") != "bytes=0-0" && failed.CompareAndSwap(false, true) {
			http.Error(w, "oops", http.StatusInternalServerError)
			return
		}
		http.ServeContent(w, r, "big.bin", time.Time{}, bytes.NewReader(data))
	}))
	defer srv.Close()
	dir := t.TempDir()
	env := &testEnv{ifaces: []Iface{iface("eth", 4, time.Millisecond)}, main: "eth", finished: make(chan struct{})}
	d := New(env, State{ID: "t13", URL: srv.URL + "/big.bin", Dir: dir, Size: -1})
	d.Start()
	waitFinished(t, env, d, 20*time.Second)
	if s := d.Summary(); s.Status != StatusCompleted {
		t.Fatalf("status %s: %s", s.Status, s.Error)
	}
	if !failed.Load() {
		t.Fatal("the server never sent its error")
	}
	if n := d.State().Links["eth"].HTTPErrors; n != 0 {
		t.Errorf("one blip counted as %d tries", n)
	}
	checkFile(t, filepath.Join(dir, "big.bin"), data)
}

func TestPauseForVPNWaitsUntilStartedAgain(t *testing.T) {
	t.Parallel()
	env := &testEnv{} // no path: the download idles until paused
	d := New(env, State{ID: "v1", URL: "https://example.com/big.iso", Dir: t.TempDir(), Size: -1,
		Status: StatusQueued, VPN: paths.VPNOnly, Links: map[string]*Link{}})
	d.Start()
	waitAsked(t, env)
	if m, _ := env.asked.Load().(paths.Mode); m != paths.VPNOnly {
		t.Fatalf("asked for paths under %q, want VPN only", m)
	}
	d.PauseForVPN()
	if d.Status() != StatusPaused || !d.WaitingForVPN() || !strings.Contains(d.Summary().Error, "VPN") {
		t.Fatalf("%q with %q, waiting for VPN %v", d.Status(), d.Summary().Error, d.WaitingForVPN())
	}
	d.Start()
	defer d.Stop(StatusPaused)
	if d.WaitingForVPN() {
		t.Fatal("still waiting for VPN once started")
	}
}

func TestPauseForVPNLeavesAPausedDownloadAlone(t *testing.T) {
	t.Parallel()
	d := New(&testEnv{}, State{ID: "v2", URL: "https://example.com/big.iso", Dir: t.TempDir(), Size: -1,
		Status: StatusPaused, VPN: paths.VPNOnly, Links: map[string]*Link{}})
	d.PauseForVPN()
	if d.WaitingForVPN() {
		t.Fatal("a download the user paused would resume by itself")
	}
}

func waitAsked(t *testing.T, env *testEnv) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for env.asked.Load() == nil {
		if time.Now().After(deadline) {
			t.Fatal("never asked for its paths")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestDiscardDeletesOnlyAnUnfinishedFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	done := New(&testEnv{}, State{ID: "c1", Dir: dir, Filename: "done.bin", Status: StatusCompleted, Links: map[string]*Link{}})
	half := New(&testEnv{}, State{ID: "c2", Dir: dir, Filename: "half.bin", Status: StatusPaused, Allocated: true, Links: map[string]*Link{}})
	for _, d := range []*Download{done, half} {
		if err := os.WriteFile(d.Path(), []byte("data"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	done.Discard(true)
	half.Discard(true)
	if _, err := os.Stat(done.Path()); err != nil {
		t.Fatal("removing a finished download deleted the user's file")
	}
	if _, err := os.Stat(half.Path()); err == nil {
		t.Fatal("the unfinished file is still there")
	}
}

func TestResumeQueuesAStoppedDownload(t *testing.T) {
	t.Parallel()
	d := New(&testEnv{}, State{ID: "r1", Dir: t.TempDir(), Status: StatusPaused, Links: map[string]*Link{}})
	d.Resume()
	if d.Status() != StatusQueued || d.Yields() || d.Rejoins() {
		t.Fatalf("resumed as %q, yields %v, rejoins %v", d.Status(), d.Yields(), d.Rejoins())
	}
}

func TestDownloadLimitHoldsAcrossInterfaces(t *testing.T) {
	t.Parallel()
	data := randomData(3 << 20)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "f.bin", time.Time{}, bytes.NewReader(data))
	}))
	defer srv.Close()
	dir := t.TempDir()
	env := &testEnv{ifaces: []Iface{iface("eth", 4, 0), iface("wifi", 4, 0)}, main: "eth"}
	start := time.Now()
	d := runToEnd(t, env, State{ID: "lim", URL: srv.URL + "/f.bin", Dir: dir, Size: -1, Limit: 1 << 20})
	if s := d.Summary(); s.Status != StatusCompleted || s.Limit != 1<<20 {
		t.Fatalf("status %s limit %d: %s", s.Status, s.Limit, s.Error)
	}
	// 3 MB at 1 MB/s, less the first burst and the probes' bytes.
	if took := time.Since(start); took < 1500*time.Millisecond {
		t.Fatalf("3 MB at 1 MB/s took %v", took)
	}
	checkFile(t, filepath.Join(dir, "f.bin"), data)
	d.SetLimit(-5)
	if got := d.State().Limit; got != 0 {
		t.Fatalf("limit after a negative one: %d, want 0 (none)", got)
	}
}

// Each link counts what its interface fetched, saved with the download, so a
// finished one can say how the file was shared between connections.
func TestLinksCountTheirBytesAndKeepThemAcrossARestart(t *testing.T) {
	t.Parallel()
	data := randomData(8 << 20)
	counts := map[string]*atomic.Int64{"eth": {}, "wifi": {}}
	srv := fileServer(t, data, counts)
	defer srv.Close()
	env := &testEnv{ifaces: []Iface{iface("eth", 2, 0), iface("wifi", 2, 0)}, main: "eth"}
	d := runToEnd(t, env, State{
		ID: "b1", URL: srv.URL + "/file/eth", Dir: t.TempDir(), Size: -1, Status: StatusQueued,
		Links: map[string]*Link{"wifi": {URL: srv.URL + "/file/wifi", Status: LinkPending}},
	})
	var sum int64
	for _, l := range d.Summary().Links {
		sum += l.Bytes
	}
	if sum != int64(len(data)) {
		t.Fatalf("links' bytes add up to %d, want the file's %d", sum, len(data))
	}
	_, saved := d.Saved()
	raw, err := json.Marshal(saved)
	if err != nil {
		t.Fatal(err)
	}
	var back State
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	for id, l := range d.State().Links {
		if back.Links[id] == nil || back.Links[id].Bytes != l.Bytes {
			t.Errorf("link %s: %d bytes after a restart, want %d", id, back.Links[id].Bytes, l.Bytes)
		}
	}
	if d.State().Links["eth"].Bytes == 0 {
		t.Error("the main link fetched nothing")
	}
}

// The time a download ran counts only while it ran: a pause before Start
// is not part of it.
func TestActiveTimeCountsOnlyTheRun(t *testing.T) {
	t.Parallel()
	data := randomData(256 << 10)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "a.bin", t0, bytes.NewReader(data))
	}))
	defer srv.Close()
	env := &testEnv{ifaces: []Iface{iface("eth", 1, 0)}, main: "eth"}
	env.finished = make(chan struct{})
	d := New(env, State{ID: "t10", URL: srv.URL + "/a.bin", Dir: t.TempDir(), Size: -1, Added: time.Now().Add(-time.Hour)})
	time.Sleep(3 * time.Second) // queued: a run takes about a second
	d.Start()
	<-env.finished
	if a := d.Summary().Active; a <= 0 || a >= 2.5 {
		t.Fatalf("active %v s, want the run only (under 2.5 s, not the 3 s queued)", a)
	}
}

func TestRetiringExtraTunnelKeepsSplitDownloadAndSavedLinks(t *testing.T) {
	t.Parallel()
	main, extra := paths.Tunnel("eth"), paths.TunnelSlot("eth", 2)
	data := randomData(16 << 20)
	srv := fileServer(t, data, nil)
	defer srv.Close()
	env := &testEnv{ifaces: []Iface{iface(main, 1, 4*time.Millisecond), iface(extra, 1, 10*time.Millisecond)},
		main: main, finished: make(chan struct{})}
	dir, url := t.TempDir(), srv.URL+"/file/any"
	d := New(env, State{ID: "extra-split", URL: url, Dir: dir, Filename: "big.bin", VPN: paths.VPNOnly,
		Size: int64(len(data)), RangeOK: true, Probed: true, Links: map[string]*Link{
			main: {URL: url, Status: LinkReady}, extra: {URL: url, Status: LinkReady},
		}})
	d.Start()
	defer d.Stop(StatusPaused)
	waitUntil(t, "bytes committed on the extra path", func() bool { return d.Summary().Links[extra].Bytes > 0 })
	env.mu.Lock()
	env.ifaces = env.ifaces[:1]
	env.mu.Unlock()
	waitFinished(t, env, d, 20*time.Second)
	checkFile(t, filepath.Join(dir, "big.bin"), data)
	_, saved := d.Saved()
	raw, err := json.Marshal(saved)
	if err != nil {
		t.Fatal(err)
	}
	var back State
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if back.Links[main] == nil || back.Links[main].Bytes == 0 || back.Links[extra] == nil || back.Links[extra].Bytes == 0 ||
		back.Links[main].Bytes+back.Links[extra].Bytes != int64(len(data)) {
		t.Fatalf("saved links lost progress: %+v", back.Links)
	}
}

func TestStalledExtraProbeDoesNotDelayMainLandingPage(t *testing.T) {
	t.Parallel()
	main, extra := paths.Tunnel("eth"), paths.TunnelSlot("eth", 2)
	probing, cancelled := make(chan struct{}), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/extra":
			close(probing)
			<-r.Context().Done()
			close(cancelled)
		case "/page":
			select {
			case <-probing:
			case <-r.Context().Done():
				return
			}
			w.Header().Set("Content-Type", "text/html")
			io.WriteString(w, "<html>landing page</html>")
		}
	}))
	defer srv.Close()
	resolved := make(chan string, 2)
	env := &testEnv{ifaces: []Iface{iface(main, 1, 0), iface(extra, 1, 0)}, main: main,
		resolve: func(_, id, _ string) { resolved <- id }}
	d := New(env, State{ID: "extra-probe", URL: srv.URL + "/page", Dir: t.TempDir(), Size: -1,
		Links: map[string]*Link{extra: {URL: srv.URL + "/extra", Status: LinkPending}}})
	d.Start()
	defer d.Stop(StatusPaused)
	select {
	case got := <-resolved:
		if got != main {
			t.Fatalf("resolved %q, want %q", got, main)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the extra probe blocked the main landing-page request")
	}
	env.mu.Lock()
	env.ifaces = env.ifaces[:1]
	env.mu.Unlock()
	select {
	case <-cancelled:
	case <-time.After(5 * time.Second):
		t.Fatal("retiring the extra path did not cancel its probe")
	}
	if got := d.State().Links[extra]; got.URL != srv.URL+"/extra" || got.Status != LinkPending {
		t.Fatalf("retiring a probe changed the saved link: %+v", got)
	}
}

func TestRetiredExtraCannotSetFileOrReplaceFirstTunnelsPrompt(t *testing.T) {
	t.Parallel()
	main, extra := paths.Tunnel("eth"), paths.TunnelSlot("eth", 2)
	const url = "https://example.com/file"
	d := New(&testEnv{}, State{ID: "extra-held", URL: url, Dir: t.TempDir(), Size: -1,
		Links: map[string]*Link{main: {URL: url, Status: LinkFailed}, extra: {URL: url, Status: LinkPending}}})
	l := d.st.Links[extra]
	l.probing()
	l.probeGen = 1
	l.hold(time.Now(), probeResult{status: 200, size: 100, name: "stale.bin"})
	usable := map[string]Iface{main: {ID: main}, extra: {ID: extra, Gen: 2}}
	d.retireExtraProbesLocked(usable)
	d.settleHeldLocked(usable, main)
	if d.st.Probed || l.Status != LinkPending {
		t.Fatalf("an answer from the previous stack set the file: %+v", l)
	}
	firstAsk := &HostKeyAsk{Host: "first.example.com"}
	d.st.HostAsk = firstAsk
	d.st.Mirrors = []Mirror{{URL: url}}
	d.applyProbeLocked(extra, l, probeResult{fail: "unknown key", hostKey: &HostKeyAsk{Host: "extra.example.com"}}, nil)
	if d.st.HostAsk != firstAsk || d.st.Mirrors[0].Dropped != "" {
		t.Fatal("a failed extra replaced the first tunnel's prompt or dropped a shared mirror")
	}
}
