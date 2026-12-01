package download

import (
	"net"
	"net/http"
	"testing"
	"time"
)

// A server that closes every connection on the TLS hello (Hetzner's speed-test
// hosts do, to Go's), on both lines: the card says so, not only "running".
func TestASiteThatClosesEveryConnectionSaysSo(t *testing.T) {
	t.Parallel()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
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
			go func() { c.Read(make([]byte, 4096)); c.Close() }() // the hello read, then a clean close: EOF
		}
	}()
	env := &testEnv{ifaces: []Iface{{ID: "eth", Conns: 1, Client: &http.Client{}}, {ID: "wlan", Conns: 1, Client: &http.Client{}}}, main: "eth", finished: make(chan struct{})}
	d := New(env, State{ID: "closes", URL: "https://" + ln.Addr().String() + "/10GB.bin"})
	d.Start()
	defer d.Stop(StatusPaused)
	var s Summary
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if s = Present(d.Summary()); s.Label == "Retrying" {
			break
		}
	}
	// status and error stay running and "" (a link retries, the download hasn't
	// failed): the card's label and note say it.
	if s.Status != StatusRunning || s.Label != "Retrying" || s.Note != "The server closed the connection early" {
		t.Fatalf("status %s, label %q, note %q", s.Status, s.Label, s.Note)
	}
}
