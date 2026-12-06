package paths

import (
	"strings"
	"testing"
)

// Under VPN only no bare interface is ever a path, whatever is up, default or
// main: a bare IPv4 or IPv6 address cannot be dialled for such a download.
func TestVPNOnlyNeverHasABarePath(t *testing.T) {
	t.Parallel()
	for mask := range 1 << 6 {
		s := Snapshot{Main: "a"}
		for i, id := range []string{"a", "b", "c"} {
			iface := Iface{ID: id, Present: true, Enabled: true, Default: i == 1}
			if mask>>i&1 == 1 {
				iface.UpTunnels = []string{Tunnel(id)}
			}
			s.Ifaces = append(s.Ifaces, iface)
		}
		for i := range s.Ifaces {
			if mask>>(3+i)&1 == 1 {
				s.Ifaces[i].Enabled = false
			}
		}
		r := For(VPNOnly, s)
		for _, p := range r.Paths {
			if !strings.HasSuffix(p, tunnelSuffix) {
				t.Fatalf("mask %b: VPN only has the bare path %q", mask, p)
			}
		}
	}
}
