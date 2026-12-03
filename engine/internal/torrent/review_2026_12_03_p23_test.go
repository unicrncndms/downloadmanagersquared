package torrent

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anacrolix/torrent/metainfo"

	"downloadmanagersquared/engine/internal/download"
)

// Review 35: the web seed lives on the main line only. When the main line is
// disconnected and the other line, already carrying the torrent, is promoted,
// the torrent must still reach its web seed. No peers exist: only the seed can finish it.
func TestReview35WebSeedSurvivesMainLineDisconnect(t *testing.T) {
	sw := newSwarm(t, 0, 2<<20)
	var hits atomic.Int32
	open := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		select {
		case <-open:
		case <-r.Context().Done():
			return
		}
		http.ServeContent(w, r, "file.bin", time.Time{}, bytes.NewReader(sw.data))
	}))
	defer srv.Close()
	defer func() {
		select {
		case <-open:
		default:
			close(open)
		}
	}()

	mk := func(id string) Iface {
		var n atomic.Int32
		ifc := sw.iface(id, &n)
		plain := ifc.Dial
		ifc.Dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
			if addr == "192.0.2.50:80" {
				return (&net.Dialer{}).DialContext(ctx, "tcp", srv.Listener.Addr().String())
			}
			return plain(ctx, network, addr)
		}
		return ifc
	}
	lines := []Iface{mk("wlan"), mk("eth")}
	s, err := NewSession(Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.SetIfaces(lines)
	m := metainfo.Magnet{InfoHash: sw.hash, DisplayName: "file.bin", Params: map[string][]string{
		"ws": {"http://192.0.2.50/file.bin"},
	}}
	tor, err := s.Add(State{ID: "ws", Magnet: download.Secret(m.String()), Info: sw.infoBytes(t), Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	tor.Start()
	defer tor.Stop(download.StatusPaused)
	waitFor(t, "both lines to carry the torrent and the seed to be asked", 20*time.Second, func() bool {
		return len(tor.lineTors()) == 2 && hits.Load() > 0
	})
	s.SetIfaces(lines[1:]) // the main line drops out; eth is promoted
	waitFor(t, "eth to be the only line", 10*time.Second, func() bool { return len(tor.lineTors()) == 1 })
	close(open)
	waitFor(t, "the torrent to finish from its web seed over the remaining line", 30*time.Second, func() bool {
		return tor.Status() == download.StatusCompleted
	})
}

// rwStall is a peer connection whose writes hang until stalled closes, like a
// socket to an unreachable peer with a full send buffer.
type rwStall struct {
	net.Conn
	stalled <-chan struct{}
}

func (c rwStall) Write(p []byte) (int, error) {
	<-c.stalled
	return c.Conn.Write(p)
}

// Review 42: turning upload off on a line must not wait for a peer whose socket
// write is stuck. SetIfaces is what the settings change and the engine tick call.
func TestReview42UploadSwitchDoesNotWaitOnAStalledPeer(t *testing.T) {
	sw := newSwarm(t, 1, 2<<20)
	hang := make(chan struct{})
	var peers atomic.Int32
	ifc := sw.iface("eth", &peers)
	plain := ifc.Dial
	ifc.Dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
		c, err := plain(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		return rwStall{Conn: c, stalled: hang}, nil
	}
	s, err := NewSession(Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.SetIfaces([]Iface{ifc})
	tor, err := s.Add(State{ID: "t1", Magnet: sw.magnet(), Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	tor.Start()
	defer tor.Stop(download.StatusPaused)
	defer close(hang) // first out: Stop and Close would wait on the stuck write
	waitFor(t, "a peer to be dialled", 10*time.Second, func() bool { return peers.Load() > 0 })
	time.Sleep(500 * time.Millisecond) // its handshake write is stuck now, holding the gate's lock

	off := ifc
	off.Upload = false
	done := make(chan struct{})
	go func() { s.SetIfaces([]Iface{off}); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("SetIfaces is still blocked 3 s after switching upload off, behind a peer's stalled write")
	}
}

// Review 31: two distinct v2-only magnets must not share an identity, or
// Engine.addTorrent (which compares InfoHash()) returns the first row for both.
func TestReview31DistinctV2MagnetsKeepDistinctIdentity(t *testing.T) {
	s, err := NewSession(Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	h1 := "1220" + "11111111111111111111111111111111111111111111111111111111111111aa"
	h2 := "1220" + "22222222222222222222222222222222222222222222222222222222222222bb"
	a, err := s.Add(State{ID: "a", Magnet: download.Secret("magnet:?xt=urn:btmh:" + h1), Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.Add(State{ID: "b", Magnet: download.Secret("magnet:?xt=urn:btmh:" + h2), Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if a.InfoHash() == b.InfoHash() {
		t.Fatalf("two different v2-only magnets share InfoHash %q", a.InfoHash())
	}
}

// Review 41: selecting only the empty files of a torrent has nothing to
// download or upload; it must finish, not sit in Seeding waiting for a ratio.
func TestReview41OnlyEmptyFilesFinishesWithoutSeeding(t *testing.T) {
	src := t.TempDir()
	os.Mkdir(filepath.Join(src, "pack"), 0o755)
	os.WriteFile(filepath.Join(src, "pack", "a_empty.bin"), nil, 0o644)
	os.WriteFile(filepath.Join(src, "pack", "b_full.bin"), make([]byte, 512<<10), 0o644)
	sw := newSwarmOf(t, 1, src, "pack", false)
	var peers atomic.Int32
	s, err := NewSession(Config{Ratio: func() float64 { return 1 }})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.SetIfaces([]Iface{sw.iface("eth", &peers)})
	tor, err := s.Add(State{ID: "t1", Magnet: sw.magnet(), Dir: t.TempDir(), Choose: true})
	if err != nil {
		t.Fatal(err)
	}
	tor.Start()
	waitFor(t, "the file list", 10*time.Second, func() bool { return tor.Status() == StatusChoosing })
	if len(sw.info.UpvertedFiles()) != 2 {
		t.Fatalf("got %d files, want 2", len(sw.info.UpvertedFiles()))
	}
	pick := make([]bool, 2)
	for i, f := range sw.info.UpvertedFiles() {
		pick[i] = f.Length == 0
	}
	if err := tor.Choose(pick, ""); err != nil {
		t.Fatal(err)
	}
	tor.Start()
	waitFor(t, "the torrent to leave the run", 10*time.Second, func() bool {
		st := tor.Status()
		return st == download.StatusCompleted || st == StatusSeeding
	})
	time.Sleep(2 * time.Second)
	if st := tor.Status(); st != download.StatusCompleted {
		t.Fatalf("status = %q after selecting only empty files, want completed (done %d of %d)", st, tor.Summary().Done, tor.Summary().Size)
	}
}
