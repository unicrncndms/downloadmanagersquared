package engine

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"downloadmanagersquared/engine/internal/download"
	"downloadmanagersquared/engine/internal/paths"
	"downloadmanagersquared/engine/internal/tunnel"
	"downloadmanagersquared/engine/internal/vpn"
	"downloadmanagersquared/engine/internal/vpn/vpntest"
)

// piaEngine is a loopback engine whose PIA is f.
func piaEngine(t *testing.T, f *vpntest.PIA) *Engine {
	t.Helper()
	old := vpnOptions
	vpnOptions = func(o *vpn.Options) { o.PIA = f.API }
	t.Cleanup(func() { vpnOptions = old })
	return loopbackEngine(t)
}

func setPIA(t *testing.T, e *Engine, user, pass string) {
	t.Helper()
	p, _ := json.Marshal(map[string]string{"user": user, "pass": pass, "region": "nl"})
	if _, err := e.Call(nil, "setPia", p); err != nil {
		t.Fatal(err)
	}
}

func TestPIALoginGivesEveryInterfaceATunnel(t *testing.T) {
	e := piaEngine(t, vpntest.NewPIA(t, false, 1))
	setPIA(t, e, "p0123456", "right")
	waitTunnelUp(t, e)
	if v := ifaceView(t, e, paths.Tunnel("lo")); !v.Present || v.Name != "VPN via Loopback" || v.Provider != "pia" {
		t.Fatalf("PIA tunnel shown as %+v", v)
	}
	if s := e.Snapshot().PIA; s.State != "ok" || s.Region != "Netherlands" {
		t.Fatalf("PIA shown as %+v", s)
	}
	// The login stays in the engine; the extension never gets it back.
	st, _ := json.Marshal(e.Snapshot())
	set, _ := json.Marshal(e.settings)
	for _, leak := range [][]byte{st, set} {
		if bytes.Contains(leak, []byte(`right`)) || bytes.Contains(leak, []byte("p0123456")) {
			t.Fatalf("the PIA login reaches the extension: %s", leak)
		}
	}
	for _, u := range e.Paths(paths.VPNOnly) {
		if u.ID == paths.Tunnel("lo") {
			return
		}
	}
	t.Fatal("the PIA tunnel isn't a path for VPN-only downloads")
}

func TestPIATunnelForwardsAPortAndTakesPeersOnIt(t *testing.T) {
	f := vpntest.NewPIA(t, true, 1)
	e := piaEngine(t, f)
	setPIA(t, e, "p0123456", "right")
	waitTunnelUp(t, e)
	if v := ifaceView(t, e, paths.Tunnel("lo")); v.Incoming != "reachable" {
		t.Fatalf("tunnel with a forwarded port shown as %q", v.Incoming)
	}
	// The VPN-only session listens on the forwarded port inside the tunnel,
	// where PIA sends incoming peers, while one of its torrents is in the swarm.
	e.syncTorrentIfaces()
	vpnTorrentInSwarm(t, e)
	if ifs := e.torrentIfacesFor(paths.VPNOnly); len(ifs) != 1 || ifs[0].Port != 47000 {
		t.Fatalf("VPN-only torrents listen on %+v, want port 47000", ifs)
	}
	waitFor(t, "a peer coming in through PIA to connect", 10*time.Second, func() bool { // the listener comes up in the background
		c, err := f.VPN.T.DialContext(t.Context(), "tcp4", "10.9.0.2:47000")
		if err == nil {
			c.Close()
		}
		return err == nil
	})
}

func vpnTorrentInSwarm(t *testing.T, e *Engine) {
	t.Helper()
	tor, err := e.session(paths.VPNOnly).Add(torrentState(fmt.Sprintf("magnet:?xt=urn:btih:%040x", 77), paths.VPNOnly, t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	tor.Start()
	t.Cleanup(func() { tor.Stop(download.StatusPaused) })
	waitFor(t, "the VPN-only session to go live", 5*time.Second, e.session(paths.VPNOnly).Live)
}

func TestNumberedTunnelPathsReachDownloadsAndTheirOwnResolvers(t *testing.T) {
	e := piaEngine(t, vpntest.NewPIA(t, false, 2))
	setPIA(t, e, "p0123456", "right")
	e.mu.Lock()
	ifaces := e.vpnIfacesLocked()
	e.mu.Unlock()
	ifaces[0].PIATunnels = 2
	firstID, extraID := paths.Tunnel("lo"), paths.TunnelSlot("lo", 2)
	waitFor(t, "both VPN paths to come up", 10*time.Second, func() bool {
		e.vpn.Tick(time.Now(), ifaces)
		e.vpn.Wait()
		return len(e.Paths(paths.VPNOnly)) == 2
	})

	ps := e.Paths(paths.Alongside)
	if len(ps) != 3 || ps[0].ID != "lo" || ps[1].ID != firstID || ps[2].ID != extraID ||
		ps[1].Client == ps[2].Client || ps[2].Dial == nil || len(e.Paths(paths.Off)) != 1 {
		t.Fatalf("download paths: %+v", ps)
	}
	tor := e.torrentIfacesFor(paths.VPNOnly)
	if len(tor) != 1 || tor[0].ID != firstID {
		t.Fatalf("torrent paths: %+v", tor)
	}
	e.mu.Lock()
	first := e.resolveReqLocked("id", firstID, "https://example.com/", "")
	extra := e.resolveReqLocked("id", extraID, "https://example.com/", "")
	e.mu.Unlock()
	if extra.Iface != extraID || extra.IfaceName != "VPN via Loopback (2)" || extra.SocksPort == 0 || extra.SocksPort == first.SocksPort {
		t.Fatalf("resolve routes: first %+v, extra %+v", first, extra)
	}
	v := ifaceView(t, e, extraID)
	if !v.Present || v.Of != "lo" || v.TunnelSlot != 2 || v.SocksPort != extra.SocksPort {
		t.Fatalf("extra tunnel view: %+v", v)
	}
}

func TestOldSettingsKeepTheDefaultPIATunnelCount(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "settings.json")
	const oldIface = `{"name":"Loopback"}`
	if err := os.WriteFile(path, []byte(`{"interfaces":{"lo":`+oldIface+`}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s, broken := loadSettings(path)
	if broken || s.Interfaces["lo"] == nil {
		t.Fatal("older settings failed to load")
	}
	iface, err := json.Marshal(s.Interfaces["lo"])
	if err != nil || string(iface) != oldIface || !s.Interfaces["lo"].untouched() {
		t.Fatalf("default changed the persisted interface: %s (%v)", iface, err)
	}
}

func TestPIATunnelCountPatchPublishesOnlyAfterSaving(t *testing.T) {
	e := piaEngine(t, vpntest.NewPIA(t, false, 2))
	firstID, extraID := paths.Tunnel("lo"), paths.TunnelSlot("lo", 2)
	choose := func(count string) Settings {
		t.Helper()
		patch := []byte(`{"id":"lo","piaTunnels":` + count + `}`)
		got, err := e.Call(nil, "setInterface", patch)
		if err != nil {
			t.Fatal(err)
		}
		return got.(Settings)
	}
	const settingsFile = "settings.json"
	filename := filepath.Join(e.dir, settingsFile)
	if got := choose("100000").Interfaces["lo"]; got.PIATunnels != paths.MaxTunnelsPerInterface || got.untouched() {
		t.Fatalf("count was not clamped or retained: %+v", got)
	}
	if limit, err := e.Call(nil, "piaTunnelLimit", nil); err != nil || limit != paths.MaxTunnelsPerInterface {
		t.Fatalf("UI tunnel limit = %v, %v", limit, err)
	}
	choose("2")
	if got := choose("null").Interfaces["lo"].PIATunnels; got != 2 {
		t.Fatalf("null changed count to %d", got)
	}
	if saved, broken := loadSettings(filename); broken || saved.Interfaces["lo"].PIATunnels != 2 {
		t.Fatal("the saved PIA preference did not round-trip")
	}
	setPIA(t, e, "p0123456", "right")
	waitFor(t, "both configured VPN paths", 10*time.Second, func() bool {
		e.tickVPN(time.Now())
		e.vpn.Wait()
		return len(e.Paths(paths.VPNOnly)) == 2
	})
	first, _ := e.vpn.Up(firstID)
	rwBlock(t, filename)
	if _, err := e.Call(nil, "setInterface", []byte(`{"id":"lo","piaTunnels":1}`)); err == nil {
		t.Fatal("count patch succeeded with settings.json blocked")
	}
	if _, up := e.vpn.Up(extraID); !up || e.settings.Interfaces["lo"].PIATunnels != 2 {
		t.Fatal("failed save changed the live count")
	}
	if err := os.Remove(filename); err != nil {
		t.Fatal(err)
	}
	if got := choose("1").Interfaces["lo"].PIATunnels; got != 0 {
		t.Fatalf("normal count kept a serialized preference: %d", got)
	}
	if raw, err := os.ReadFile(filename); err != nil || bytes.Contains(raw, []byte("piaTunnels")) {
		t.Fatalf("single tunnel encoding: %v, field present %v", err, bytes.Contains(raw, []byte("piaTunnels")))
	}
	if _, ok := e.vpn.StatusFor(extraID, time.Now()); ok {
		t.Fatal("extra stayed configured after shrinking")
	}
	if same, up := e.vpn.Up(firstID); !up || same.Client != first.Client {
		t.Fatal("shrinking the count changed the first tunnel")
	}
	priv, pub, err := tunnel.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	importConf(t, e, newVPNServer(t, pub), priv)
	waitTunnelUp(t, e)
	choose("2")
	if _, present := e.vpn.StatusFor(extraID, time.Now()); present {
		t.Fatal("PIA supplemented an imported config")
	}
	if got := e.settings.Interfaces["lo"].PIATunnels; got != 2 {
		t.Fatalf("import discarded the PIA preference: %d", got)
	}
	if err := e.removeTunnel("lo"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the preferred PIA slots to return", 10*time.Second, func() bool {
		e.tickVPN(time.Now())
		e.vpn.Wait()
		return len(e.Paths(paths.VPNOnly)) == 2
	})
}
