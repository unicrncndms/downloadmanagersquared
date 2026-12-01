package torrent

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anacrolix/torrent/metainfo"

	"downloadmanagersquared/engine/internal/download"
)

// A web seed or a .torrent source (ws=, xs=, as=) that is, or redirects to, an
// address on this machine is never connected to. A "public" web seed, which the
// test's interface reaches at 192.0.2.50, is: that is the control, so a silent
// loopback means refused, not that nothing was tried.
func TestWebSeedsAndSourcesNeverReachThisMachine(t *testing.T) {
	t.Parallel()
	var lan, pub atomic.Int32
	loop := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { lan.Add(1); http.NotFound(w, r) }))
	defer loop.Close()
	// The public seed answers a redirect to the loopback server, as a hostile one would.
	away := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pub.Add(1)
		http.Redirect(w, r, loop.URL+"/file.bin", http.StatusFound)
	}))
	defer away.Close()

	sw := newSwarm(t, 0, 300<<10)
	var peers atomic.Int32
	ifc := sw.iface("eth", &peers)
	plain := ifc.Dial
	ifc.Dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr == "192.0.2.50:80" {
			return (&net.Dialer{}).DialContext(ctx, "tcp", away.Listener.Addr().String())
		}
		if addr == loop.Listener.Addr().String() {
			return (&net.Dialer{}).DialContext(ctx, "tcp", addr) // reachable: only a failed guard shows in lan
		}
		return plain(ctx, network, addr)
	}
	// What a hostile magnet names: the loopback server directly (ws, xs, as), the
	// public one that redirects there, and a LAN peer.
	loopHost := loop.Listener.Addr().String()
	m := metainfo.Magnet{InfoHash: sw.hash, DisplayName: "file.bin", Params: map[string][]string{
		"ws":   {"http://" + loopHost + "/ws.bin", "http://192.0.2.50/ws.bin"},
		"xs":   {"http://" + loopHost + "/x.torrent", "http://192.0.2.50/x.torrent"},
		"as":   {"http://" + loopHost + "/a.bin"},
		"x.pe": {"127.0.0.1:1"},
	}}
	s, err := NewSession(Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.SetIfaces([]Iface{ifc})
	tor, err := s.Add(State{ID: "ws", Magnet: download.Secret(m.String()), Info: sw.infoBytes(t), Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	tor.Start()
	waitFor(t, "the public seed to be asked (and to redirect)", 20*time.Second, func() bool { return pub.Load() > 0 })
	time.Sleep(2 * time.Second) // the redirect is followed at once; give it and the rest time to show
	if n := lan.Load(); n != 0 {
		t.Fatalf("the loopback server got %d requests from web seeds, sources or a redirect", n)
	}
}
