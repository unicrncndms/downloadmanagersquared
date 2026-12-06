package engine

import (
	"bytes"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"downloadmanagersquared/engine/internal/download"
	"downloadmanagersquared/engine/internal/paths"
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
