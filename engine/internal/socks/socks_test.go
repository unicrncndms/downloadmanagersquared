package socks

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"downloadmanagersquared/engine/internal/winutil"
)

// fakePath records what the server dials and answers with one end of a pipe.
type fakePath struct {
	mu     sync.Mutex
	dialed []string
	names  map[string][]net.IP
	ipv6   bool // the path has IPv6
}

func (p *fakePath) path() Path {
	return Path{
		Dial: func(_ context.Context, _, addr string) (net.Conn, error) {
			p.mu.Lock()
			p.dialed = append(p.dialed, addr)
			p.mu.Unlock()
			a, b := net.Pipe()
			go io.Copy(io.Discard, b)
			return a, nil
		},
		Lookup: func(_ context.Context, host string) ([]net.IP, error) {
			if ips, ok := p.names[host]; ok {
				return ips, nil
			}
			return nil, errors.New("no such host")
		},
		IPv6: func() bool { return p.ipv6 },
	}
}

func listen(t *testing.T, p *fakePath) *Server {
	t.Helper()
	s, err := Listen(p.path())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// connect asks the server for a CONNECT to host:443 and returns its reply
// code, or -1 if it closed the connection without one.
func connect(t *testing.T, s *Server, host string) int {
	t.Helper()
	code, _ := connectATYP(t, s, host)
	return code
}

// connectATYP is connect, also returning the address type of the reply.
func connectATYP(t *testing.T, s *Server, host string) (code int, atyp byte) {
	t.Helper()
	c, err := net.Dial("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(s.Port())))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.Write([]byte{5, 1, 0}); err != nil {
		return -1, 0
	}
	var m [2]byte
	if _, err := io.ReadFull(c, m[:]); err != nil {
		return -1, 0
	}
	req := []byte{5, 1, 0}
	if ip := net.ParseIP(host); ip != nil && strings.Contains(host, ":") { // IPv6, also ::ffff:a.b.c.d
		req = append(append(req, 4), ip.To16()...)
	} else if ip != nil {
		req = append(append(req, 1), ip.To4()...)
	} else {
		req = append(append(req, 3, byte(len(host))), host...)
	}
	req = binary.BigEndian.AppendUint16(req, 443)
	c.Write(req)
	var rep [4]byte
	if _, err := io.ReadFull(c, rep[:]); err != nil {
		return -1, 0
	}
	rest := 6
	if rep[3] == 4 {
		rest = 18
	}
	if _, err := io.ReadFull(c, make([]byte, rest)); err != nil {
		return -1, 0
	}
	return int(rep[1]), rep[3]
}

func TestAClientOfTheSameUserGetsThrough(t *testing.T) {
	t.Parallel()
	p := &fakePath{}
	s := listen(t, p)
	if code := connect(t, s, "93.184.215.14"); code != repSucceeded {
		t.Fatalf("reply %d, want success", code)
	}
	if len(p.dialed) != 1 || p.dialed[0] != "93.184.215.14:443" {
		t.Fatalf("dialed %v", p.dialed)
	}
}

func TestClientsOfOtherUsersAreClosed(t *testing.T) {
	old := clientOwner
	t.Cleanup(func() { clientOwner = old })
	for _, fake := range []func(client, server *net.TCPAddr) (uint32, string, error){
		func(_, _ *net.TCPAddr) (uint32, string, error) { return 4242, "S-1-5-21-1-2-3-1001", nil },
		func(_, _ *net.TCPAddr) (uint32, string, error) { return 0, "", errors.New("no row in the TCP table") },
	} {
		clientOwner = fake
		p := &fakePath{}
		s := listen(t, p)
		if code := connect(t, s, "93.184.215.14"); code != -1 {
			t.Fatalf("reply %d, want the connection closed", code)
		}
		if len(p.dialed) != 0 {
			t.Fatalf("dialed %v for another user", p.dialed)
		}
	}
}

func TestOnlyPublicTargetsAreDialled(t *testing.T) {
	t.Parallel()
	p := &fakePath{names: map[string][]net.IP{
		"router.home":   {net.IPv4(192, 168, 1, 1)},
		"mixed.example": {net.IPv4(10, 1, 2, 3), net.IPv4(93, 184, 215, 14)},
		"example.com":   {net.IPv4(93, 184, 215, 14)},
	}}
	s := listen(t, p)
	for _, target := range []string{"10.0.0.1", "127.0.0.1", "169.254.169.254", "100.64.0.1", "router.home"} {
		if code := connect(t, s, target); code != repNotAllowed {
			t.Errorf("%s: reply %d, want %d (not allowed)", target, code, repNotAllowed)
		}
	}
	if len(p.dialed) != 0 {
		t.Fatalf("dialed %v", p.dialed)
	}
	for _, target := range []string{"example.com", "mixed.example"} {
		if code := connect(t, s, target); code != repSucceeded {
			t.Errorf("%s: reply %d, want success", target, code)
		}
	}
	if len(p.dialed) != 2 || p.dialed[0] != "93.184.215.14:443" || p.dialed[1] != "93.184.215.14:443" {
		t.Fatalf("dialed %v, want only the public address", p.dialed)
	}
}

func TestTheOwnProcessOwnsItsLoopbackConnection(t *testing.T) {
	t.Parallel()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	c, err := net.Dial("tcp4", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_, user, err := clientOwner(c.LocalAddr().(*net.TCPAddr), ln.Addr().(*net.TCPAddr))
	if err != nil {
		t.Fatal(err)
	}
	if me, _ := winutil.CurrentUserSID(); user != me {
		t.Fatalf("owner %s, want %s", user, me)
	}
}

func TestAnOwnerWhoseUserCantBeReadIsRefused(t *testing.T) {
	old := clientOwner
	t.Cleanup(func() { clientOwner = old })
	clientOwner = func(_, _ *net.TCPAddr) (uint32, string, error) {
		return 4242, "", errors.New("access denied")
	}
	p := &fakePath{}
	s := listen(t, p)
	if code := connect(t, s, "93.184.215.14"); code != -1 {
		t.Fatalf("reply %d, want the connection closed", code)
	}
	if len(p.dialed) != 0 {
		t.Fatalf("dialed %v", p.dialed)
	}
}

func TestNoLocalOrSpecialTargetIsDialled(t *testing.T) {
	t.Parallel()
	p := &fakePath{names: map[string][]net.IP{
		"localhost":      {net.IPv4(127, 0, 0, 1), net.IPv6loopback},
		"mapped.example": {net.ParseIP("::ffff:127.0.0.1"), net.ParseIP("::ffff:192.168.0.1")},
		"v6only.example": {net.ParseIP("2606:2800:220:1::1")},
	}}
	s := listen(t, p)
	for _, target := range []string{
		"0.0.0.0", "127.1.2.3", "172.16.0.1", "192.168.0.1", "224.0.0.1", "239.255.255.250",
		"255.255.255.255", "localhost", "mapped.example", "v6only.example",
	} {
		if code := connect(t, s, target); code != repNotAllowed {
			t.Errorf("%s: reply %d, want %d (not allowed)", target, code, repNotAllowed)
		}
	}
	if len(p.dialed) != 0 {
		t.Fatalf("dialed %v", p.dialed)
	}
}

func TestAnIPv6TargetIsRefusedUndialled(t *testing.T) {
	t.Parallel()
	p := &fakePath{}
	s := listen(t, p)
	c, err := net.Dial("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(s.Port())))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	c.Write([]byte{5, 1, 0})
	var m [2]byte
	if _, err := io.ReadFull(c, m[:]); err != nil {
		t.Fatal(err)
	}
	req := append([]byte{5, 1, 0, 4}, net.IPv6loopback...)
	c.Write(binary.BigEndian.AppendUint16(req, 443))
	var rep [10]byte
	if _, err := io.ReadFull(c, rep[:]); err != nil {
		t.Fatal(err)
	}
	if rep[1] != repAddrNotSupported {
		t.Fatalf("reply %d, want %d", rep[1], repAddrNotSupported)
	}
	if len(p.dialed) != 0 {
		t.Fatalf("dialed %v", p.dialed)
	}
}

func TestGarbageFromAClientClosesOnlyItsConnection(t *testing.T) {
	t.Parallel()
	p := &fakePath{}
	s := listen(t, p)
	for _, junk := range [][]byte{
		{4, 1, 0},                        // SOCKS4
		{5, 255},                         // claims 255 methods, sends none
		{5, 1, 0, 5, 9, 0},               // unknown command
		{5, 1, 0, 5, 1, 0, 3, 0, 1, 187}, // empty host name
	} {
		c, err := net.Dial("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(s.Port())))
		if err != nil {
			t.Fatal(err)
		}
		c.Write(junk)
		if tc, ok := c.(*net.TCPConn); ok {
			tc.CloseWrite()
		}
		c.SetDeadline(time.Now().Add(5 * time.Second))
		io.Copy(io.Discard, c)
		c.Close()
	}
	if len(p.dialed) != 0 {
		t.Fatalf("dialed %v", p.dialed)
	}
	if code := connect(t, s, "93.184.215.14"); code != repSucceeded {
		t.Fatalf("reply %d after garbage, want success", code)
	}
}

// Through a path with IPv6, a public IPv6 target is dialled, given as an
// address or found by name (AAAA), and the reply says IPv6.
func TestAPublicIPv6TargetGoesThroughAPathWithIPv6(t *testing.T) {
	t.Parallel()
	p := &fakePath{ipv6: true, names: map[string][]net.IP{
		"v6only.example": {net.ParseIP("2606:2800:220:1::1")},
		"dual.example":   {net.IPv4(93, 184, 215, 14), net.ParseIP("2606:2800:220:1::2")},
	}}
	s := listen(t, p)
	for _, target := range []string{"2606:2800:220:1::1", "v6only.example"} {
		if code, atyp := connectATYP(t, s, target); code != repSucceeded || atyp != 4 {
			t.Errorf("%s: reply %d with address type %d, want success over IPv6 (4)", target, code, atyp)
		}
	}
	if code, atyp := connectATYP(t, s, "dual.example"); code != repSucceeded || atyp != 1 {
		t.Errorf("dual.example: reply %d, address type %d, want IPv4 first", code, atyp)
	}
	want := []string{"[2606:2800:220:1::1]:443", "[2606:2800:220:1::1]:443", "93.184.215.14:443"}
	if !slices.Equal(p.dialed, want) {
		t.Fatalf("dialed %v, want %v", p.dialed, want)
	}
}

// No private IPv6 target, and no mapped or NAT64 address hiding a private
// IPv4 one, is dialled; a NAT64 address of a public IPv4 one is.
func TestPrivateIPv6TargetsAreRefused(t *testing.T) {
	t.Parallel()
	p := &fakePath{ipv6: true, names: map[string][]net.IP{"lan.example": {net.ParseIP("fd00::1"), net.ParseIP("fe80::1")}}}
	s := listen(t, p)
	for _, target := range []string{
		"::1", "::", "fe80::1", "febf::1", "fc00::1", "fd12:3456::1", "ff02::1", "ff0e::1", "2001:db8::1",
		"::ffff:192.168.1.1", "::ffff:127.0.0.1", "64:ff9b::a00:1" /* 10.0.0.1 */, "64:ff9b::7f00:1", /* 127.0.0.1 */
		"lan.example",
	} {
		if code := connect(t, s, target); code != repNotAllowed {
			t.Errorf("%s: reply %d, want %d (not allowed)", target, code, repNotAllowed)
		}
	}
	if len(p.dialed) != 0 {
		t.Fatalf("dialed %v", p.dialed)
	}
	if code := connect(t, s, "64:ff9b::5db8:d70e"); code != repSucceeded { // 93.184.215.14
		t.Errorf("a NAT64 address of a public IPv4 one: reply %d", code)
	}
	if code := connect(t, s, "::ffff:93.184.215.14"); code != repSucceeded {
		t.Errorf("a mapped public IPv4 address: reply %d", code)
	}
	if want := []string{"[64:ff9b::5db8:d70e]:443", "93.184.215.14:443"}; !slices.Equal(p.dialed, want) {
		t.Errorf("dialed %v, want %v", p.dialed, want)
	}
}

// The 6to4 and Teredo prefixes carry an IPv4 address too: a private one is
// refused, a public one is dialled.
func TestSixToFourAndTeredoTargetsCheckTheirIPv4(t *testing.T) {
	t.Parallel()
	p := &fakePath{ipv6: true}
	s := listen(t, p)
	for _, target := range []string{"2002:7f00:1::", "2001::80ff:fffe", "::7f00:1", "fec0::1"} {
		if code := connect(t, s, target); code != repNotAllowed {
			t.Errorf("%s: reply %d, want %d (not allowed)", target, code, repNotAllowed)
		}
	}
	if len(p.dialed) != 0 {
		t.Fatalf("dialed %v", p.dialed)
	}
	for _, target := range []string{"2002:5db8:d70e::", "2001::a247:28f1"} { // 93.184.215.14 in each
		if code := connect(t, s, target); code != repSucceeded {
			t.Errorf("%s: reply %d, want success", target, code)
		}
	}
}

// Close ends a relay that is carrying traffic, not only the listener.
func TestCloseEndsTheRelaysUnderWay(t *testing.T) {
	t.Parallel()
	p := &fakePath{}
	s := listen(t, p)
	c, err := net.Dial("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(s.Port())))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	c.Write([]byte{5, 1, 0})
	var m [2]byte
	if _, err := io.ReadFull(c, m[:]); err != nil {
		t.Fatal(err)
	}
	c.Write(binary.BigEndian.AppendUint16([]byte{5, 1, 0, 1, 93, 184, 215, 14}, 443))
	var rep [10]byte
	if _, err := io.ReadFull(c, rep[:]); err != nil || rep[1] != repSucceeded {
		t.Fatalf("reply %v, error %v; want success", rep[1], err)
	}
	s.Close()
	_, err = c.Read(make([]byte, 1))
	var ne net.Error
	if err == nil || errors.As(err, &ne) && ne.Timeout() {
		t.Fatalf("relay still open after Close: %v", err)
	}
}

func TestViaTakesItsRouteAtEachUse(t *testing.T) {
	t.Parallel()
	up := false
	var dialed []string
	p := Via(func() (Route, error) {
		if !up {
			return Route{}, errors.New("the path is down")
		}
		return Route{
			Dial: func(_ context.Context, _, addr string) (net.Conn, error) {
				dialed = append(dialed, addr)
				return nil, nil
			},
			Lookup: func(_ context.Context, host string) ([]net.IP, error) {
				return []net.IP{net.IPv4(93, 184, 215, 14)}, nil
			},
		}, nil
	}, nil)
	ctx := context.Background()
	if _, err := p.Dial(ctx, "tcp", "93.184.215.14:443"); err == nil {
		t.Fatal("dialed while the path is down")
	}
	if _, err := p.Lookup(ctx, "example.com"); err == nil {
		t.Fatal("looked up while the path is down")
	}
	up = true
	if _, err := p.Dial(ctx, "tcp", "93.184.215.14:443"); err != nil {
		t.Fatal(err)
	}
	if ips, err := p.Lookup(ctx, "example.com"); err != nil || len(ips) != 1 {
		t.Fatalf("lookup %v, %v; want one address", ips, err)
	}
	if !slices.Equal(dialed, []string{"93.184.215.14:443"}) {
		t.Fatalf("dialed %v", dialed)
	}
}
