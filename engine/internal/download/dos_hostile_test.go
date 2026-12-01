package download

import (
	"bufio"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A server that answers with 100 MB of header lines is cut off by the client's header limit:
// the download ends with an error and the process does not hold the headers.
func TestAServerSendingHugeHeadersEndsTheDownloadAsFailed(t *testing.T) {
	t.Parallel()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				bufio.NewReader(c).ReadString('\n')
				w := bufio.NewWriter(c)
				w.WriteString("HTTP/1.1 200 OK\r\n")
				for range 100 << 10 { // 100 MB in 1 KiB lines
					fmt.Fprintf(w, "X-Junk: %01000d\r\n", 0)
				}
				w.Flush()
			}()
		}
	}()
	linkError(t, State{ID: "hdr", URL: "http://" + ln.Addr().String() + "/f.bin", Dir: t.TempDir(), Size: -1}, "exceeded")
}

// linkError starts a download and waits for its link to report an error containing want;
// it must not have completed. The download retries on its own, so it is stopped here.
func linkError(t *testing.T, st State, want string) {
	t.Helper()
	env := &testEnv{ifaces: []Iface{iface("eth", 1, 0)}, main: "eth", finished: make(chan struct{})}
	d := New(env, st)
	d.Start()
	defer d.Stop(StatusPaused)
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		s := d.Summary()
		if s.Status == StatusCompleted {
			t.Fatal("a hostile server's answer completed the download")
		}
		for _, l := range s.Links {
			if strings.Contains(l.Error, want) {
				return
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("no link error containing %q: %+v", want, d.Summary().Links)
}

// An endless redirect chain is stopped by the client's limit of 10.
func TestAnEndlessRedirectChainStops(t *testing.T) {
	t.Parallel()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Redirect(w, r, fmt.Sprintf("/r%d", hits.Load()), http.StatusFound)
	}))
	defer srv.Close()
	linkError(t, State{ID: "loop", URL: srv.URL + "/start", Dir: t.TempDir(), Size: -1}, "redirects")
	if n := hits.Load(); n > 11*8 { // 10 redirects per try, a few tries
		t.Fatalf("%d requests for one endless chain", n)
	}
}

// A body that sends one byte and then nothing is ended by the stall timer, and the partial
// file is kept for a resume rather than called complete.
func TestABodyThatStallsEndsByTheStallTimer(t *testing.T) {
	old := stallTimeout
	stallTimeout = 300 * time.Millisecond
	defer func() { stallTimeout = old }()
	release := make(chan struct{})
	defer close(release)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1000000")
		w.Write([]byte("x"))
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	linkError(t, State{ID: "stall", URL: srv.URL + "/s.bin", Dir: t.TempDir(), Size: -1}, "sent nothing")
}
