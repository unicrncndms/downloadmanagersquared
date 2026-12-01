package engine

import (
	"net"
	"testing"

	"downloadmanagersquared/engine/internal/netif"
)

func ifaceAt(id, name string) netif.Interface {
	return netif.Interface{ID: id, Name: name, IPv4: net.IPv4(127, 0, 0, 1)}
}

func colorOf(t *testing.T, e *Engine, id string) int {
	t.Helper()
	e.mu.Lock()
	defer e.mu.Unlock()
	is := e.settings.Interfaces[id]
	if is == nil || is.Color == nil {
		t.Fatalf("%s has no colour", id)
	}
	return *is.Color
}

func TestColorsAreGivenInTheOrderThePagesListThemAndNeverChange(t *testing.T) {
	t.Parallel()
	e, err := open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	// A user from before colours: both interfaces are remembered without one.
	// The pages listed them by name, so Ethernet was 0 and Wi-Fi 1.
	e.mu.Lock()
	e.refreshInterfacesLocked([]netif.Interface{ifaceAt("wifi", "Wi-Fi"), ifaceAt("eth", "Ethernet")})
	e.mu.Unlock()
	if c := [2]int{colorOf(t, e, "eth"), colorOf(t, e, "wifi")}; c != [2]int{0, 1} {
		t.Fatalf("colours = %v, want Ethernet 0 and Wi-Fi 1", c)
	}
	// One that sorts first appears: the others keep theirs, it takes the lowest free.
	e.mu.Lock()
	e.refreshInterfacesLocked([]netif.Interface{ifaceAt("wifi", "Wi-Fi"), ifaceAt("eth", "Ethernet"), ifaceAt("a", "Alpha")})
	e.mu.Unlock()
	if c := [3]int{colorOf(t, e, "eth"), colorOf(t, e, "wifi"), colorOf(t, e, "a")}; c != [3]int{0, 1, 2} {
		t.Fatalf("colours = %v, want 0, 1 and 2 for the new one", c)
	}
	// A remembered but absent interface keeps its colour taken.
	e.mu.Lock()
	e.refreshInterfacesLocked([]netif.Interface{ifaceAt("eth", "Ethernet"), ifaceAt("b", "Beta")})
	e.mu.Unlock()
	if c := colorOf(t, e, "b"); c != 3 {
		t.Fatalf("new colour = %d, want 3", c)
	}
	if v := ifaceView(t, e, "eth"); v.Color != 0 {
		t.Fatalf("view colour = %d, want 0", v.Color)
	}
}

func TestSeventhInterfaceSharesAColour(t *testing.T) {
	t.Parallel()
	s := Settings{Interfaces: map[string]*IfaceSettings{}}
	var ids []string
	for _, id := range []string{"a", "b", "c", "d", "e", "f", "g"} {
		s.Interfaces[id] = &IfaceSettings{}
		ids = append(ids, id)
	}
	s.assignColors(ids)
	for i, id := range ids {
		if want := i % colorCount; *s.Interfaces[id].Color != want {
			t.Fatalf("%s = %d, want %d", id, *s.Interfaces[id].Color, want)
		}
	}
}

func TestSetInterfaceColorIsValidated(t *testing.T) {
	t.Parallel()
	e, err := open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	e.mu.Lock()
	e.refreshInterfacesLocked([]netif.Interface{ifaceAt("eth", "Ethernet")})
	e.mu.Unlock()
	set := func(body string) {
		t.Helper()
		if _, err := e.Call(nil, "setInterface", []byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	set(`{"id":"eth","color":4}`)
	if c := colorOf(t, e, "eth"); c != 4 {
		t.Fatalf("colour = %d, want 4", c)
	}
	for _, bad := range []string{`{"id":"eth","color":6}`, `{"id":"eth","color":-1}`} {
		set(bad)
		if c := colorOf(t, e, "eth"); c != 4 {
			t.Fatalf("%s changed the colour to %d", bad, c)
		}
	}
	// A shared colour is allowed.
	e.mu.Lock()
	e.refreshInterfacesLocked([]netif.Interface{ifaceAt("eth", "Ethernet"), ifaceAt("wifi", "Wi-Fi")})
	e.mu.Unlock()
	set(`{"id":"wifi","color":4}`)
	if colorOf(t, e, "wifi") != 4 {
		t.Fatal("two connections can't share a colour")
	}
}

func TestLabelReplacesTheWindowsNameAndForgetDropsAnAbsentInterface(t *testing.T) {
	t.Parallel()
	e, err := open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	e.mu.Lock()
	e.refreshInterfacesLocked([]netif.Interface{ifaceAt("eth", "Ethernet 3")})
	e.mu.Unlock()
	lbl := "  Office  "
	e.setInterface(ifacePatch{ID: "eth", Label: &lbl})
	if v := ifaceView(t, e, "eth"); v.Name != "Office" || v.WindowsName != "Ethernet 3" {
		t.Fatalf("name = %q / %q, want Office / Ethernet 3", v.Name, v.WindowsName)
	}
	if err := e.forgetInterface("eth"); err == nil {
		t.Fatal("forgot a connection that is in use")
	}
	e.mu.Lock()
	e.refreshInterfacesLocked(nil) // it is gone
	e.mu.Unlock()
	if err := e.forgetInterface("eth"); err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.settings.Interfaces["eth"] != nil || e.ifaces["eth"] != nil {
		t.Fatal("still remembered")
	}
}

func TestAnAdapterMadeAnewPerConnectLeavesNoEntries(t *testing.T) {
	t.Parallel()
	e, err := open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	const pia = "PIA OpenVPN WinTUN Adapter"
	e.mu.Lock()
	e.refreshInterfacesLocked([]netif.Interface{ifaceAt("eth", "Ethernet"), ifaceAt("pia1", pia)})
	e.settings.Interfaces["eth"].Label = "Cable"
	e.mu.Unlock()
	first := colorOf(t, e, "pia1")
	// The PIA app reconnects: its adapter comes back with a new id.
	e.mu.Lock()
	e.refreshInterfacesLocked([]netif.Interface{ifaceAt("eth", "Ethernet"), ifaceAt("pia2", pia)})
	e.mu.Unlock()
	e.mu.Lock()
	_, old := e.settings.Interfaces["pia1"]
	_, oldEnt := e.ifaces["pia1"]
	n := len(e.settings.Interfaces)
	e.mu.Unlock()
	if old || oldEnt || n != 2 {
		t.Fatalf("pia1 kept: settings %v, entry %v, %d interfaces saved", old, oldEnt, n)
	}
	if c := colorOf(t, e, "pia2"); c != first {
		t.Fatalf("pia2 colour = %d, want pia1's %d", c, first)
	}
	// One the user changed stays, even when another of its name turns up.
	e.mu.Lock()
	e.settings.Interfaces["pia2"].Label = "VPN"
	e.refreshInterfacesLocked([]netif.Interface{ifaceAt("eth", "Ethernet"), ifaceAt("pia3", pia)})
	_, kept := e.settings.Interfaces["pia2"]
	e.mu.Unlock()
	if !kept {
		t.Fatal("pia2, labelled by the user, was forgotten")
	}
}

func TestTunnelKeepsItsColourWhenConnectionsComeAndGo(t *testing.T) {
	t.Parallel()
	e, err := open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	e.mu.Lock()
	e.refreshInterfacesLocked([]netif.Interface{ifaceAt("eth", "Ethernet"), ifaceAt("wifi", "Wi-Fi")})
	e.settings.assignTunnelColors([]string{"wifi"})
	c := *e.settings.Interfaces["wifi"].TunnelColor
	e.mu.Unlock()
	if c == 0 || c == 1 {
		t.Fatalf("tunnel colour = %d, want one no connection uses", c)
	}
	// A new connection and a second tunnel: the first tunnel's colour stays, the new ones take others.
	e.mu.Lock()
	defer e.mu.Unlock()
	e.refreshInterfacesLocked([]netif.Interface{ifaceAt("a", "Alpha"), ifaceAt("eth", "Ethernet"), ifaceAt("wifi", "Wi-Fi")})
	e.settings.assignTunnelColors([]string{"eth", "wifi"})
	if got := *e.settings.Interfaces["wifi"].TunnelColor; got != c {
		t.Fatalf("tunnel colour moved from %d to %d", c, got)
	}
	seen := map[int]string{}
	for _, id := range []string{"a", "eth", "wifi"} {
		is := e.settings.Interfaces[id]
		for k, p := range map[string]*int{id: is.Color, id + "~vpn": is.TunnelColor} {
			if p == nil {
				continue
			}
			if other, ok := seen[*p]; ok {
				t.Fatalf("%s and %s share colour %d with colours still free", k, other, *p)
			}
			seen[*p] = k
		}
	}
}

func TestHiddenConnectionIsNotUsed(t *testing.T) {
	t.Parallel()
	e, err := open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	e.mu.Lock()
	e.refreshInterfacesLocked([]netif.Interface{ifaceAt("eth", "Ethernet")})
	e.settings.Interfaces["eth"].Hidden = true
	used := e.enabledLocked(e.ifaces["eth"])
	e.mu.Unlock()
	if used {
		t.Fatal("a hidden connection is used")
	}
	if v := ifaceView(t, e, "eth"); !v.Hidden || v.Enabled {
		t.Fatalf("view = hidden %v enabled %v, want hidden and off", v.Hidden, v.Enabled)
	}
}
