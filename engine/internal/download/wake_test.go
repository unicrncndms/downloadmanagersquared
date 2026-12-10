package download

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// With a slow tick, a small download still ends within a fraction of it: the
// probe's answer, the workers and the end are woken, not waited for. Not
// parallel: it changes the tick every download shares.
func TestADownloadDoesNotWaitForTheTickBetweenItsSteps(t *testing.T) {
	old := tickEvery
	tickEvery = 3 * time.Second
	defer func() { tickEvery = old }()
	data := randomData(256 << 10)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "x.bin", time.Time{}, bytes.NewReader(data))
	}))
	defer srv.Close()
	env := &testEnv{ifaces: []Iface{iface("eth", 2, 0)}, main: "eth"}
	start := time.Now()
	d := runToEnd(t, env, State{ID: "w1", URL: srv.URL + "/x.bin", Dir: t.TempDir(), Size: -1})
	if d.Summary().Status != StatusCompleted {
		t.Fatalf("status %s", d.Summary().Status)
	}
	// Probe, worker start and completion each cost one tick (3 s) without the wake.
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("took %v with a %v tick", took, tickEvery)
	}
}

// The last bytes of a file do not wait for the stall timeout of a line that
// went quiet: an idle line takes them after endStall.
func TestAnIdleLineTakesTheLastBytesOfAStalledOne(t *testing.T) {
	t.Parallel()
	data := randomData(6 << 20)
	var stalled atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") != "" && !strings.HasPrefix(r.Header.Get("Range"), "bytes=0-") && stalled.CompareAndSwap(false, true) {
			var a, b int
			fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-%d", &a, &b)
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", a, b, len(data)))
			w.Header().Set("Content-Length", fmt.Sprint(b-a+1)) // headers out, then nothing
			w.WriteHeader(http.StatusPartialContent)
			w.Write(data[a : a+256<<10]) // some bytes, then silence: a line that went quiet
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			return
		}
		http.ServeContent(w, r, "x.bin", time.Time{}, bytes.NewReader(data))
	}))
	defer srv.Close()
	env := &testEnv{ifaces: []Iface{iface("eth", 2, 0)}, main: "eth"}
	start := time.Now()
	dir := t.TempDir()
	d := runToEnd(t, env, State{ID: "w2", URL: srv.URL + "/x.bin", Dir: dir, Size: -1})
	if d.Summary().Status != StatusCompleted {
		t.Fatalf("status %s: %s", d.Summary().Status, d.Summary().Error)
	}
	if !stalled.Load() {
		t.Skip("no request was stalled")
	}
	if took := time.Since(start); took > 15*time.Second {
		t.Fatalf("took %v: the stalled line held the end until its stall timeout", took)
	}
	checkFile(t, filepath.Join(dir, "x.bin"), data)
}

// A server that is slow to send its first byte is not cut over and over: only
// a request that sent bytes and went quiet is.
func TestASlowFirstByteOnTheLastChunkStillCompletes(t *testing.T) {
	t.Parallel()
	data := randomData(6 << 20)
	var delayed atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") != "" && !strings.HasPrefix(r.Header.Get("Range"), "bytes=0-") && delayed.CompareAndSwap(false, true) {
			select {
			case <-time.After(6 * time.Second):
			case <-r.Context().Done():
				return
			}
		}
		http.ServeContent(w, r, "x.bin", time.Time{}, bytes.NewReader(data))
	}))
	defer srv.Close()
	env := &testEnv{ifaces: []Iface{iface("eth", 2, 0)}, main: "eth"}
	dir := t.TempDir()
	d := runToEnd(t, env, State{ID: "w3", URL: srv.URL + "/x.bin", Dir: dir, Size: -1})
	if d.Summary().Status != StatusCompleted {
		t.Fatalf("status %s: %s", d.Summary().Status, d.Summary().Error)
	}
	checkFile(t, filepath.Join(dir, "x.bin"), data)
}

// Without ranges one request fetches the whole file: a pause in it is not an
// end-of-download stall, and the file is not fetched twice.
func TestAPauseInAWholeFileRequestIsNotCut(t *testing.T) {
	t.Parallel()
	data := randomData(2 << 20)
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Length", fmt.Sprint(len(data)))
		w.Write(data[:1<<20])
		w.(http.Flusher).Flush()
		time.Sleep(5 * time.Second)
		w.Write(data[1<<20:])
	}))
	defer srv.Close()
	env := &testEnv{ifaces: []Iface{iface("eth", 4, 0)}, main: "eth"}
	dir := t.TempDir()
	d := runToEnd(t, env, State{ID: "w4", URL: srv.URL + "/x.bin", Dir: dir, Size: -1})
	if d.Summary().Status != StatusCompleted {
		t.Fatalf("status %s: %s", d.Summary().Status, d.Summary().Error)
	}
	if n := requests.Load(); n != 2 { // the probe and the one fetch
		t.Fatalf("%d requests", n)
	}
	checkFile(t, filepath.Join(dir, "x.bin"), data)
}
