package torrent

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	atorrent "github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"

	"downloadmanagersquared/engine/internal/download"
)

// 10^4 idle connections from one host open on the listener, which never say a
// word: the listener goes on taking peers, and a real leecher still gets the whole file.
func TestAFloodOfInboundConnectionsLeavesTheListenerServing(t *testing.T) {
	// not parallel: it floods from 127.0.0.2, which other tests' peers share
	sw := newSwarm(t, 0, 1<<20)
	leech := sw.leecher(t, "192.0.2.50:6881")
	port := freePort(t)
	s, err := NewSession(Config{Ratio: func() float64 { return 1 }, Port: port})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var dialed atomic.Int32
	ifc := sw.iface("eth", &dialed)
	ifc.Dial = func(context.Context, string, string) (net.Conn, error) { return nil, fmt.Errorf("outgoing blocked") }
	ifc.Listen = func(port int) (net.Listener, error) { return net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port)) }
	s.SetIfaces([]Iface{ifc})
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, sw.info.Name), sw.data, 0o644); err != nil {
		t.Fatal(err)
	}
	tor, err := s.Add(State{ID: "flood", Magnet: sw.magnet(), Info: sw.infoBytes(t), Dir: dir, Owned: sw.owned(dir)})
	if err != nil {
		t.Fatal(err)
	}
	tor.Start()
	waitFor(t, "the torrent to seed", 10*time.Second, func() bool { return tor.Status() == StatusSeeding })
	var open []net.Conn
	defer func() {
		for _, c := range open {
			c.Close()
		}
	}()
	// The flood comes from another address than the leecher: the client holds at
	// most a few unfinished handshakes per address, so one host can't crowd out the rest.
	attacker := net.Dialer{Timeout: 5 * time.Second, LocalAddr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 2)}}
	for range 10000 {
		c, err := attacker.Dial("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			break // the system's own limit on connections: what was opened is the flood
		}
		open = append(open, c)
	}
	if len(open) < 1000 {
		t.Fatalf("only %d connections opened", len(open))
	}
	leech.AddPeers([]atorrent.PeerInfo{{Addr: ipPortAddr{net.IPv4(127, 0, 0, 1), port}}})
	waitFor(t, "the leecher to complete during the flood", 60*time.Second, func() bool { return leech.BytesCompleted() == int64(len(sw.data)) })
}

// A fake peer on loopback that completes the handshake, then sends one hostile
// message. fakePeer reports whether the engine closed the connection.
type fakePeer struct {
	ln     net.Listener
	hits   atomic.Int32
	closed chan struct{}
}

func ltep(id byte, payload []byte) []byte {
	b := binary.BigEndian.AppendUint32(nil, uint32(2+len(payload)))
	return append(append(b, 20, id), payload...)
}

func extHandshake(t *testing.T, m map[string]any) []byte {
	t.Helper()
	b, err := bencode.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return ltep(0, b)
}

func newFakePeer(t *testing.T, hash metainfo.Hash, hostile ...[]byte) *fakePeer {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakePeer{ln: ln, closed: make(chan struct{})}
	t.Cleanup(func() { ln.Close() })
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		f.hits.Add(1)
		hs := make([]byte, 68)
		if _, err := io.ReadFull(c, hs); err != nil {
			return
		}
		reply := append([]byte("\x13BitTorrent protocol"), 0, 0, 0, 0, 0, 0x10, 0, 0) // extension protocol
		reply = append(reply, hash[:]...)
		reply = append(reply, []byte("-XX0001-hostile12345")...)
		c.Write(reply)
		for _, h := range hostile {
			c.Write(h)
		}
		// The engine closes the connection, or it stays open until the test ends.
		c.SetReadDeadline(time.Now().Add(15 * time.Second))
		if _, err := io.Copy(io.Discard, c); err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				return
			}
		}
		close(f.closed)
	}()
	return f
}

// Peers that send what no peer should: the engine drops them (or ignores the message), does not panic
// and goes on downloading from an honest seeder.
func TestHostilePeersAreDroppedAndTheEngineGoesOn(t *testing.T) {
	t.Parallel()
	big := bytes.Repeat([]byte("A"), 8<<20)
	manyAddrs := bytes.Repeat([]byte{192, 0, 2, 77, 0x1a, 0xe1}, 100000) // 10^5 compact IPv4 peers
	pex, _ := bencode.Marshal(map[string]any{"added": string(manyAddrs)})
	badIndex := func(id byte) []byte { // have (4), request (6) or piece (7) naming a piece that does not exist
		p := binary.BigEndian.AppendUint32(nil, 0x7fffffff)
		if id != 4 {
			p = append(p, make([]byte, 8)...)
		}
		return append(binary.BigEndian.AppendUint32(nil, uint32(1+len(p))), append([]byte{id}, p...)...)
	}
	for _, c := range []struct {
		name    string
		hostile [][]byte
		dropped bool // the connection must be closed; else only survival is asserted
	}{
		{"extended handshake of 8 MiB", [][]byte{extHandshake(t, map[string]any{"m": map[string]any{}, "junk": string(big)})}, true},
		{"ut_metadata size 2^31", [][]byte{extHandshake(t, map[string]any{"m": map[string]any{"ut_metadata": 1}, "metadata_size": int64(1) << 31})}, false},
		{"PEX with 10^5 addresses", [][]byte{extHandshake(t, map[string]any{"m": map[string]any{"ut_pex": 2}}), ltep(2, pex)}, false},
		{"have of a piece that does not exist", [][]byte{badIndex(4)}, true},
		{"request of a piece that does not exist", [][]byte{badIndex(6)}, false},
		{"piece data of a piece that does not exist", [][]byte{badIndex(7)}, false},
		{"a message of 2^32-1 bytes", [][]byte{{0xff, 0xff, 0xff, 0xff, 5}}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			sw := newSwarm(t, 1, 300<<10)
			fake := newFakePeer(t, sw.hash, c.hostile...)
			var peers atomic.Int32
			ifc := sw.iface("eth", &peers)
			plain := ifc.Dial
			ifc.Dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
				if addr == "192.0.2.99:6881" {
					return (&net.Dialer{}).DialContext(ctx, "tcp", fake.ln.Addr().String())
				}
				return plain(ctx, network, addr)
			}
			m := metainfo.Magnet{InfoHash: sw.hash, DisplayName: "file.bin", Params: map[string][]string{"x.pe": {"192.0.2.99:6881"}}}
			for a := range sw.addrs {
				m.Params.Add("x.pe", a)
			}
			s, err := NewSession(Config{})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			s.SetIfaces([]Iface{ifc})
			tor, err := s.Add(State{ID: "h", Magnet: download.Secret(m.String()), Dir: t.TempDir()})
			if err != nil {
				t.Fatal(err)
			}
			tor.Start()
			waitFor(t, "the hostile peer to be dialed", 20*time.Second, func() bool { return fake.hits.Load() > 0 })
			if c.dropped {
				select {
				case <-fake.closed:
				case <-time.After(10 * time.Second):
					t.Fatal("the hostile peer was not dropped")
				}
			}
			// The engine still serves: the honest seeder's data arrives (the torrent finishes or seeds).
			waitFor(t, "the download from the honest seeder", 30*time.Second, func() bool {
				st := tor.Status()
				return st == download.StatusCompleted || st == StatusSeeding || st == StatusChoosing
			})
			if err := tor.Summary().Error; strings.TrimSpace(err) != "" {
				t.Errorf("the torrent failed: %s", err)
			}
		})
	}
}
