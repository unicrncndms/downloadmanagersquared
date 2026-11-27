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

// InternalIP: loopback, private, link-local (cloud metadata), CGNAT, unspecified,
// multicast. What a public server must not make this engine connect to.
func InternalIP(ip net.IP) bool {
	a, ok := netip.AddrFromSlice(ip)
	if !ok {
		return true
	}
	a = a.Unmap()
	return a.IsLoopback() || a.IsPrivate() || a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() ||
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
