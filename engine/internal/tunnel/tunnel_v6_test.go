package tunnel

import (
	"context"
	"testing"
	"time"
)

// A tunnel carries IPv4 only: a dial to an IPv6 address inside it fails, and
// is never turned into a dial outside it. Whether a site's AAAA is reached from
// the bare IPv6 address under `alongside` is not this package's: the bare path
// is allowed there by the mode's definition, and a tunnel path has no IPv6. A
// documented limit, not a bug: the VPN-only mode has no bare path at all
// (paths.TestVPNOnlyNeverHasABarePath).
func TestATunnelNeverDialsIPv6(t *testing.T) {
	t.Parallel()
	_, client, _ := pair(t)
	for _, c := range [][2]string{
		{"tcp", "[2001:db8::1]:80"},
		{"tcp6", "[2001:db8::1]:80"},
		{"udp6", "[2001:db8::1]:53"},
	} {
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		conn, err := client.DialContext(ctx, c[0], c[1])
		cancel()
		if err == nil {
			conn.Close()
			t.Errorf("%s %s: the tunnel dialled IPv6", c[0], c[1])
		}
	}
}
