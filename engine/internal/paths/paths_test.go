package paths

import (
	"slices"
	"testing"
)

func TestModeDecidesThePaths(t *testing.T) {
	t.Parallel()
	wifi := Iface{ID: "wifi", Present: true, Enabled: true, Default: true}
	eth := Iface{ID: "eth", Present: true, Enabled: true}
	tests := []struct {
		name string
		mode Mode
		snap Snapshot
		want []string
		wait bool
	}{
		{"off uses bare interfaces, main first", Off,
			Snapshot{Ifaces: []Iface{eth, wifi}}, []string{"wifi", "eth"}, false},
		{"off ignores tunnels", Off,
			Snapshot{Ifaces: []Iface{up(eth), up(wifi)}}, []string{"wifi", "eth"}, false},
		{"alongside adds the tunnels that are up", Alongside,
			Snapshot{Ifaces: []Iface{up(eth), wifi}}, []string{"wifi", "eth", "eth~vpn"}, false},
		{"vpn only uses only tunnels, the main interface's first", VPNOnly,
			Snapshot{Ifaces: []Iface{up(eth), up(wifi)}}, []string{"wifi~vpn", "eth~vpn"}, false},
		{"vpn only without the main interface's tunnel leads with another", VPNOnly,
			Snapshot{Ifaces: []Iface{up(eth), wifi}}, []string{"eth~vpn"}, false},
		{"vpn only with no tunnel up waits", VPNOnly,
			Snapshot{Ifaces: []Iface{eth, wifi}}, nil, true},
		{"off with no interface does not wait", Off,
			Snapshot{}, nil, false},
		{"a chosen main interface leads", Off,
			Snapshot{Main: "eth", Ifaces: []Iface{eth, wifi}}, []string{"eth", "wifi"}, false},
		{"a disabled chosen main falls back to the default route", Off,
			Snapshot{Main: "eth", Ifaces: []Iface{{ID: "eth", Present: true}, wifi}}, []string{"wifi"}, false},
		{"without a default route the lowest ID leads", Off,
			Snapshot{Ifaces: []Iface{{ID: "b", Present: true, Enabled: true}, {ID: "a", Present: true, Enabled: true}}}, []string{"a", "b"}, false},
		{"a missing interface's tunnel is no path", VPNOnly,
			Snapshot{Ifaces: []Iface{{ID: "eth", Enabled: true, UpTunnels: []string{Tunnel("eth")}}}}, nil, true},
		{"a disabled interface's tunnel is no path", Alongside,
			Snapshot{Ifaces: []Iface{{ID: "eth", Present: true, UpTunnels: []string{Tunnel("eth")}}, wifi}}, []string{"wifi"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := For(tt.mode, tt.snap)
			if !slices.Equal(r.Paths, tt.want) || r.Wait != tt.wait {
				t.Fatalf("got %v wait=%v, want %v wait=%v", r.Paths, r.Wait, tt.want, tt.wait)
			}
		})
	}
}

func TestOldStateWithoutAModeReadsAsOff(t *testing.T) {
	t.Parallel()
	if m := ParseMode("", Off); m != Off {
		t.Fatalf("got %q", m)
	}
	if m := ParseMode("bogus", Alongside); m != Alongside {
		t.Fatalf("got %q", m)
	}
}

func up(i Iface) Iface {
	i.UpTunnels = []string{Tunnel(i.ID)}
	return i
}

func TestTunnelSlotsAndTorrentSnapshot(t *testing.T) {
	t.Parallel()
	for slot := 1; slot <= MaxTunnelsPerInterface; slot++ {
		id := TunnelSlot("eth", slot)
		if base, ok := IfaceOf(id); base != "eth" || !ok || TunnelSlotOf(id) != slot {
			t.Fatalf("slot %d did not round-trip via %q", slot, id)
		}
	}
	for _, id := range []string{"eth", "eth~vpn1", "eth~vpn02", "eth~vpn+2", "eth~vpn999", "~vpn"} {
		if base, ok := IfaceOf(id); base != id || ok || TunnelSlotOf(id) != 0 {
			t.Fatalf("accepted invalid tunnel path %q", id)
		}
	}
	extra, first := TunnelSlot("eth", 3), Tunnel("wifi")
	snap := Snapshot{Main: "eth", Ifaces: []Iface{
		{ID: "eth", Present: true, Enabled: true, UpTunnels: []string{extra}},
		{ID: "wifi", Present: true, Enabled: true, UpTunnels: []string{first}},
	}}
	if got := For(VPNOnly, snap.FirstTunnelsOnly()).Paths; !slices.Equal(got, []string{first}) {
		t.Fatalf("torrent paths: %v", got)
	}
	if got := For(VPNOnly, snap).Paths; !slices.Equal(got, []string{first, extra}) {
		t.Fatalf("VPN paths: %v", got)
	}
	snap.Ifaces = snap.Ifaces[:1]
	snap.Ifaces[0].UpTunnels = append(snap.Ifaces[0].UpTunnels, TunnelSlot("eth", 12))
	if For(VPNOnly, snap).Wait || !For(VPNOnly, snap.FirstTunnelsOnly()).Wait {
		t.Fatal("only HTTP may use an extra without a first tunnel")
	}
	if got := For(VPNOnly, snap).Paths[0]; got != extra {
		t.Fatalf("main path %s, want the lowest up slot %s", got, extra)
	}
}
