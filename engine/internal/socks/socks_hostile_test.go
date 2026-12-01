package socks

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strconv"
	"testing"
	"time"
)

// request sends a greeting and then req, and returns the first reply bytes
// (nil if the connection was closed without one).
func request(t *testing.T, s *Server, greet, req []byte) []byte {
	t.Helper()
	c, err := net.Dial("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(s.Port())))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	c.Write(greet)
	var m [2]byte
	if _, err := io.ReadFull(c, m[:]); err != nil {
		return nil
	}
	c.Write(req)
	b := make([]byte, 10)
	n, _ := io.ReadFull(c, b)
	return b[:n]
}

func TestBindAndUDPAssociateAreRefusedAndSOCKS4IsClosed(t *testing.T) {
	t.Parallel()
	p := &fakePath{}
	s := listen(t, p)
	for cmd, name := range map[byte]string{2: "BIND", 3: "UDP ASSOCIATE"} {
		rep := request(t, s, []byte{5, 1, 0}, []byte{5, cmd, 0, 1, 93, 184, 215, 14, 1, 187})
		if len(rep) < 2 || rep[1] != repCmdNotSupported {
			t.Errorf("%s: reply %v, want %d", name, rep, repCmdNotSupported)
		}
	}
	if rep := request(t, s, []byte{4, 1, 1, 187, 93, 184, 215, 14, 0}, nil); len(rep) != 0 {
		t.Errorf("SOCKS4 got %v, want the connection closed", rep)
	}
	if len(p.dialed) != 0 {
		t.Fatalf("dialed %v", p.dialed)
	}
}

func TestAddressTypeZeroAndA255ByteHostAreNotDialled(t *testing.T) {
	t.Parallel()
	p := &fakePath{}
	s := listen(t, p)
	rep := request(t, s, []byte{5, 1, 0}, []byte{5, 1, 0, 0, 93, 184, 215, 14, 1, 187})
	if len(rep) < 2 || rep[1] != repAddrNotSupported {
		t.Errorf("ATYP 0: reply %v, want %d", rep, repAddrNotSupported)
	}
	host := make([]byte, 255)
	for i := range host {
		host[i] = 'a'
	}
	req := append([]byte{5, 1, 0, 3, 255}, host...)
	rep = request(t, s, []byte{5, 1, 0}, binary.BigEndian.AppendUint16(req, 443))
	if len(rep) < 2 || rep[1] == repSucceeded {
		t.Errorf("a 255-byte host: reply %v", rep)
	}
	if len(p.dialed) != 0 {
		t.Fatalf("dialed %v", p.dialed)
	}
}

// A resolver that reads "127.1", "2130706433" or "0x7f.1" as a loopback address
// (as inet_aton does) still gets nothing: the address is checked after the
// lookup.
func TestOddSpellingsOfLoopbackAreRefusedAfterTheLookup(t *testing.T) {
	t.Parallel()
	lo := []net.IP{net.IPv4(127, 0, 0, 1)}
	p := &fakePath{names: map[string][]net.IP{"0x7f.1": lo, "2130706433": lo, "127.1": lo, "0177.0.0.1": lo}}
	s := listen(t, p)
	for name := range p.names {
		if code := connect(t, s, name); code != repNotAllowed {
			t.Errorf("%s: reply %d, want %d", name, code, repNotAllowed)
		}
	}
	if len(p.dialed) != 0 {
		t.Fatalf("dialed %v", p.dialed)
	}
}

// One public and one private address for a name (DNS rebinding): only the
// public one is ever dialled.
func TestAMixedAnswerDialsOnlyThePublicAddress(t *testing.T) {
	t.Parallel()
	p := &fakePath{names: map[string][]net.IP{"rebind.example": {net.IPv4(192, 168, 1, 10), net.IPv4(93, 184, 215, 14), net.IPv4(127, 0, 0, 1)}}}
	s := listen(t, p)
	if code := connect(t, s, "rebind.example"); code != repSucceeded {
		t.Fatalf("reply %d", code)
	}
	if len(p.dialed) != 1 || p.dialed[0] != "93.184.215.14:443" {
		t.Fatalf("dialed %v", p.dialed)
	}
}

func TestTenThousandConnectionsAreBoundedAndTheServerStaysUp(t *testing.T) {
	old := clientOwner
	t.Cleanup(func() { clientOwner = old })
	var mine string
	clientOwner = func(_, _ *net.TCPAddr) (uint32, string, error) { return 1, mine, nil }
	p := &fakePath{}
	s := listen(t, p)
	mine = s.sid
	var conns []net.Conn
	for range 10000 {
		c, err := net.Dial("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(s.Port())))
		if err != nil {
			break
		}
		conns = append(conns, c)
	}
	// Count the connections the server still holds: the rest were closed. One
	// still in the accept backlog looks held too until the server reaches it,
	// so on a busy machine count again until the backlog has drained.
	open := 0
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		open = 0
		for _, c := range conns {
			c.SetReadDeadline(time.Now().Add(time.Millisecond))
			if _, err := c.Read(make([]byte, 1)); err != nil && !errors.Is(err, io.EOF) && !isReset(err) {
				open++ // timed out: still held, waiting for a greeting
			}
		}
		if open <= maxConns || time.Now().After(deadline) {
			break
		}
	}
	if open > maxConns {
		t.Errorf("%d connections held at once, the cap is %d", open, maxConns)
	}
	for _, c := range conns {
		c.Close()
	}
	time.Sleep(200 * time.Millisecond)
	if code := connect(t, s, "93.184.215.14"); code != repSucceeded {
		t.Fatalf("after the flood the server answers %d", code)
	}
}

func isReset(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && !ne.Timeout()
}

func TestAFloodOfRefusedConnectionsFromOneProcessKeepsOneEntry(t *testing.T) {
	old := clientOwner
	t.Cleanup(func() { clientOwner = old })
	clientOwner = func(_, _ *net.TCPAddr) (uint32, string, error) { return 4242, "S-1-5-21-other", nil }
	s := listen(t, &fakePath{})
	for range 500 {
		c, err := net.Dial("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(s.Port())))
		if err != nil {
			t.Fatal(err)
		}
		c.Close()
	}
	time.Sleep(300 * time.Millisecond)
	s.mu.Lock()
	n := len(s.refused)
	s.mu.Unlock()
	if n != 1 {
		t.Fatalf("%d entries in the refused map for one process", n)
	}
}
