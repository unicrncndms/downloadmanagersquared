// Package paths decides which paths a download may use under its VPN mode: bare
// interfaces, their tunnels, or both, and which of them is the main path.
package paths

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
)

// Mode is a download's VPN mode, fixed when it is added.
type Mode string

const (
	Off       Mode = "off"       // bare interfaces only
	Alongside Mode = "alongside" // bare interfaces and their tunnels
	VPNOnly   Mode = "vpn"       // tunnels only; wait while none is up
)

// Iface is what the policy needs to know about one interface.
type Iface struct {
	ID        string
	Present   bool
	Enabled   bool
	Default   bool     // carries the Windows default route
	UpTunnels []string // path IDs, possibly with gaps
}

// Snapshot is the interfaces at one moment, and the main interface the user chose.
type Snapshot struct {
	Main   string
	Ifaces []Iface
}

// FirstTunnelsOnly keeps the paths that can carry torrent traffic.
func (s Snapshot) FirstTunnelsOnly() Snapshot {
	cloned := false
	for i, iface := range s.Ifaces {
		first := Tunnel(iface.ID)
		if len(iface.UpTunnels) == 0 || (len(iface.UpTunnels) == 1 && iface.UpTunnels[0] == first) {
			continue
		}
		if !cloned {
			s.Ifaces = slices.Clone(s.Ifaces)
			cloned = true
		}
		s.Ifaces[i].UpTunnels = nil
		if slices.Contains(iface.UpTunnels, first) {
			s.Ifaces[i].UpTunnels = []string{first}
		}
	}
	return s
}

// Result is the paths a mode allows, the main path first.
type Result struct {
	Paths []string
	Wait  bool // VPN only and no tunnel is up: the download must not run
}

// For decides the paths a download in mode m may use. The main path is the
// main interface, or under VPN only its tunnel, else the first tunnel up.
func For(m Mode, s Snapshot) Result {
	usable := s.usable()
	main := MainInterface(s)
	var r Result
	for _, i := range usable {
		if m != VPNOnly {
			r.Paths = append(r.Paths, i.ID)
		}
		if m != Off {
			r.Paths = append(r.Paths, i.UpTunnels...)
		}
	}
	if m == VPNOnly {
		main = Tunnel(main)
	}
	slices.SortFunc(r.Paths, func(a, b string) int {
		switch {
		case a == b:
			return 0
		case a == main:
			return -1
		case b == main:
			return 1
		}
		baseA, slotA := splitTunnel(a)
		baseB, slotB := splitTunnel(b)
		if m == VPNOnly && (slotA == 1) != (slotB == 1) {
			if slotA == 1 {
				return -1
			}
			return 1
		}
		if baseA == baseB && slotA > 1 && slotB > 1 {
			return cmp.Compare(slotA, slotB)
		}
		return strings.Compare(a, b)
	})
	r.Wait = m == VPNOnly && len(r.Paths) == 0
	return r
}

// MainInterface is the chosen main interface, else the one with the Windows
// default route, else the lowest ID; "" when none is present and enabled.
func MainInterface(s Snapshot) string {
	return mainOf(s.Main, s.usable())
}

// ParseMode reads a mode name, "" or unknown giving def.
func ParseMode(s string, def Mode) Mode {
	switch m := Mode(s); m {
	case Off, Alongside, VPNOnly:
		return m
	}
	return def
}

// A tunnel is a path of its own: downloads, links and the resolver know it by
// its interface's ID with this suffix.
const tunnelSuffix = "~vpn"

// MaxTunnelsPerInterface bounds the PIA tunnel count and its path IDs.
const MaxTunnelsPerInterface = 32

// TunnelCount is the effective count for a PIA interface. Zero uses the default.
func TunnelCount(preference int) int {
	return max(1, min(preference, MaxTunnelsPerInterface))
}

// Tunnel is the path ID of an interface's tunnel.
func Tunnel(ifaceID string) string { return ifaceID + tunnelSuffix }

// TunnelSlot returns the path ID for slot, or an empty string outside the supported range.
func TunnelSlot(ifaceID string, slot int) string {
	switch {
	case slot == 1:
		return Tunnel(ifaceID)
	case slot >= 2 && slot <= MaxTunnelsPerInterface:
		return Tunnel(ifaceID) + strconv.Itoa(slot)
	default:
		return ""
	}
}

// TunnelSlotOf returns the slot of a tunnel path, or zero for other paths.
func TunnelSlotOf(id string) int {
	_, slot := splitTunnel(id)
	return slot
}

// IfaceOf splits a path ID into its interface and whether it is the tunnel.
func IfaceOf(id string) (string, bool) {
	if i, slot := splitTunnel(id); slot != 0 {
		return i, true
	}
	return id, false
}

func splitTunnel(id string) (string, int) {
	base, suffix, ok := strings.Cut(id, tunnelSuffix)
	if !ok || base == "" {
		return id, 0
	}
	if suffix == "" {
		return base, 1
	}
	slot, err := strconv.Atoi(suffix)
	if err != nil || slot < 2 || slot > MaxTunnelsPerInterface || suffix != strconv.Itoa(slot) {
		return id, 0
	}
	return base, slot
}

// usable are the interfaces present and enabled.
func (s Snapshot) usable() []Iface {
	var out []Iface
	for _, i := range s.Ifaces {
		if i.Present && i.Enabled {
			out = append(out, i)
		}
	}
	return out
}

// mainOf: the chosen main interface, else the Windows default route, else the lowest ID.
func mainOf(chosen string, usable []Iface) string {
	var fallback string
	for _, i := range usable {
		if i.ID == chosen {
			return chosen
		}
	}
	for _, i := range usable {
		if i.Default {
			return i.ID
		}
		if fallback == "" || i.ID < fallback {
			fallback = i.ID
		}
	}
	return fallback
}
