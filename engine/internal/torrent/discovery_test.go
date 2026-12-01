package torrent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"sync/atomic"
	"testing"
	"time"

	atorrent "github.com/anacrolix/torrent"
)

func TestPrivateTorrentOffersNoPEX(t *testing.T) {
	t.Parallel()
	for _, private := range []bool{false, true} {
		var sw *swarm
		if private {
			sw = newPrivateSwarm(t, 1, 256<<10)
		} else {
			sw = newSwarm(t, 1, 256<<10)
		}
		var peers atomic.Int32
		s, err := NewSession(Config{})
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		s.SetIfaces([]Iface{sw.iface("eth", &peers)})
		tor, err := s.Add(State{ID: "t1", Magnet: sw.magnet(), Info: sw.infoBytes(t), Dir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		tor.Start()
		waitFor(t, "the download", 30*time.Second, func() bool { return tor.Status() == StatusSeeding || tor.Status() == "completed" })
		if sw.pexSeen.Load() == private {
			t.Fatalf("private %v: PEX offered to the peer = %v", private, sw.pexSeen.Load())
		}
	}
}

// dhtNode is a DHT bootstrap node that only records what it is asked.
type dhtNode struct {
	pc       net.PacketConn
	received atomic.Value // [][]byte
}

func newDHTNode(t *testing.T) *dhtNode {
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	n := &dhtNode{pc: pc}
	n.received.Store([][]byte{})
	go func() {
		buf := make([]byte, 2048)
		for {
			k, _, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			n.received.Store(append(n.received.Load().([][]byte), bytes.Clone(buf[:k])))
		}
	}()
	return n
}

// asked is whether any query mentioned the info hash.
func (n *dhtNode) asked(hash []byte) bool {
	for _, p := range n.received.Load().([][]byte) {
		if bytes.Contains(p, hash) {
			return true
		}
	}
	return false
}

func TestPrivateTorrentStaysOffTheDHT(t *testing.T) {
	t.Parallel()
	for _, private := range []bool{false, true} {
		var sw *swarm
		if private {
			sw = newPrivateSwarm(t, 0, 256<<10)
		} else {
			sw = newSwarm(t, 0, 256<<10)
		}
		node := newDHTNode(t)
		_, port, _ := net.SplitHostPort(node.pc.LocalAddr().String())
		s, err := NewSession(Config{DHTBootstrap: []string{"dht.test:" + port}})
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		var peers atomic.Int32
		ifc := sw.iface("eth", &peers)
		ifc.LookupIP = func(context.Context, string) ([]net.IP, error) { return []net.IP{net.IPv4(127, 0, 0, 1)}, nil }
		s.SetIfaces([]Iface{ifc})
		tor, err := s.Add(State{ID: "t1", Magnet: sw.magnet(), Info: sw.infoBytes(t), Dir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		tor.Start()
		if !private {
			waitFor(t, "the public torrent's DHT lookup", 10*time.Second, func() bool { return node.asked(sw.hash[:]) })
			continue
		}
		time.Sleep(5 * time.Second)
		if node.asked(sw.hash[:]) {
			t.Fatal("the private torrent was looked up on the DHT")
		}
	}
}

func TestInterfaceListensOnItsOwnForwardedPort(t *testing.T) {
	// not parallel: it waits on fixed forwarded ports
	sw := newSwarm(t, 0, 256<<10)
	s, err := NewSession(Config{Port: freePort(t)})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var peers atomic.Int32
	ifc := sw.iface("lo~vpn", &peers)
	var listened []int
	ifc.Listen = func(port int) (net.Listener, error) {
		listened = append(listened, port)
		return net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
	}
	ifc.Port = freePort(t) // the port PIA forwards to this tunnel
	s.SetIfaces([]Iface{ifc})
	inSwarm(t, s, sw)
	first := ifc.Port
	ifc.Port = freePort(t) // a new forwarded port after the tunnel came back
	s.SetIfaces([]Iface{ifc})
	if len(listened) != 2 || listened[0] != first || listened[1] != ifc.Port {
		t.Fatalf("listened on %v, want the forwarded %d and then %d", listened, first, ifc.Port)
	}
	if ds := s.lines()[0].dhtServers(); len(ds) != 1 || ds[0].(portedDHT).port != ifc.Port {
		t.Fatalf("DHT announces %+v, want the forwarded port", ds)
	}
}

// announceRecorder is a DHT server that only records what it's asked to announce.
type announceRecorder struct {
	atorrent.DhtServer
	port    int
	implied bool
}

func (a *announceRecorder) Announce(_ [20]byte, port int, implied bool) (atorrent.DhtAnnounce, error) {
	a.port, a.implied = port, implied
	return nil, errors.New("recorded")
}

func TestDHTAnnouncesTheInterfacesPort(t *testing.T) {
	t.Parallel()
	rec := &announceRecorder{}
	portedDHT{DhtServer: rec, port: 47123}.Announce([20]byte{}, 6881, true)
	if rec.port != 47123 || rec.implied {
		t.Fatalf("announced port %d implied %v, want 47123 stated", rec.port, rec.implied)
	}
	portedDHT{DhtServer: rec}.Announce([20]byte{}, 6881, true)
	if rec.port != 6881 || !rec.implied {
		t.Fatal("an interface that doesn't listen should announce as the client does")
	}
}
