package netif

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"sync/atomic"
)

// ErrInternalTarget is a refused connection to this machine or a private network.
var ErrInternalTarget = errors.New("refused: the server sent the download to an address on this machine or a private network")

var (
	compat = netip.MustParsePrefix("::/96") // the deprecated IPv4-compatible range, never public
	nat64  = netip.MustParsePrefix("64:ff9b::/96")
)

// InternalIP: loopback, private, link-local (cloud metadata), CGNAT, unspecified,
// multicast, and an IPv6 address that carries one of those as IPv4 (mapped,
// compatible, NAT64, 6to4). What a public server must not make this engine
// connect to.
func InternalIP(ip net.IP) bool {
	a, ok := netip.AddrFromSlice(ip)
	if !ok {
		return true
	}
	a = a.Unmap()
	if b := a.As16(); a.Is6() {
		switch {
		case nat64.Contains(a):
			return InternalIP(b[12:])
		case b[0] == 0x20 && b[1] == 0x02: // 6to4: the IPv4 address follows the prefix
			return InternalIP(b[2:6])
		}
	}
	return compat.Contains(a) || a.IsLoopback() || a.IsPrivate() || a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() ||
		a.IsUnspecified() || a.IsMulticast() || CGNAT.Contains(a)
}

type guardKey struct{}

type guard struct {
	on, refused atomic.Bool
	cancel      context.CancelFunc
}

// WithGuard marks a request (and the redirects it follows) so a connection it
// gets refuses an internal address once a server chose the target: from the
// start when serverChosen (a mirror), else after the request has reached a
// public host. A link the user gave may point at a LAN host, and a LAN host
// may redirect within the LAN. Needs a client from NewHTTPClient. The address
// checked is the one connected, after DNS, so rebinding can't get around it,
// and it covers a pooled connection too. shortcut: the connect itself happens
// (nothing is sent); resolve first if that ever matters.
func WithGuard(ctx context.Context, serverChosen bool) context.Context {
	g := &guard{}
	g.on.Store(serverChosen)
	ctx, g.cancel = context.WithCancel(ctx) // ends with the caller's ctx; cancelled early only to refuse
	return context.WithValue(ctx, guardKey{}, g)
}

// guardTransport enforces WithGuard on each connection a request gets.
type guardTransport struct{ *http.Transport }

func (t guardTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	g, _ := req.Context().Value(guardKey{}).(*guard)
	if g == nil {
		return t.Transport.RoundTrip(req)
	}
	req = req.WithContext(httptrace.WithClientTrace(req.Context(), &httptrace.ClientTrace{GotConn: func(i httptrace.GotConnInfo) {
		if a, ok := i.Conn.RemoteAddr().(*net.TCPAddr); ok && !InternalIP(a.IP) {
			g.on.Store(true)
		} else if g.on.Load() {
			g.refused.Store(true)
			g.cancel()
		}
	}}))
	resp, err := t.Transport.RoundTrip(req)
	if g.refused.Load() {
		if resp != nil {
			resp.Body.Close()
		}
		return nil, ErrInternalTarget
	}
	return resp, err
}
