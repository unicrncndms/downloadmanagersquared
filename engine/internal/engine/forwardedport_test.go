package engine

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"downloadmanagersquared/engine/internal/paths"
	"downloadmanagersquared/engine/internal/tunnel"
	"downloadmanagersquared/engine/internal/vpn/vpntest"
)

func setForwarded(e *Engine, port int) error {
	p, _ := json.Marshal(map[string]any{"iface": "lo", "port": port})
	_, err := e.Call(nil, "setForwardedPort", p)
	return err
}

func TestATypedInPortIsListenedOnInsideTheTunnel(t *testing.T) {
	e, srv, _ := pmpTunnel(t, func(e *Engine) {
		if err := setForwarded(e, 41000); err != nil {
			t.Fatal(err)
		}
	})
	v := ifaceView(t, e, paths.Tunnel("lo"))
	if v.Incoming != "forwarded" || v.ForwardedPort != 41000 {
		t.Fatalf("tunnel shown as incoming %q, port %d; want forwarded, 41000", v.Incoming, v.ForwardedPort)
	}
	e.syncTorrentIfaces()
	vpnTorrentInSwarm(t, e)
	if ifs := e.torrentIfacesFor(paths.VPNOnly); len(ifs) != 1 || ifs[0].Port != 41000 {
		t.Fatalf("VPN-only torrents listen on %+v, want port 41000", ifs)
	}
	waitFor(t, "a peer coming in through the VPN server to connect", 10*time.Second, func() bool { // the listener comes up in the background
		c, err := srv.T.DialContext(t.Context(), "tcp4", "10.9.0.2:41000")
		if err == nil {
			c.Close()
		}
		return err == nil
	})
}

func TestAlongsideLeavesTheForwardedPortToVPNOnly(t *testing.T) {
	e, _, _ := pmpTunnel(t, nil)
	tunnelID := paths.Tunnel("lo")
	for mode, want := range map[paths.Mode]int{paths.Alongside: 0, paths.VPNOnly: 51234} {
		found := false
		for _, line := range e.torrentIfacesFor(mode) {
			if line.ID == tunnelID {
				found = true
				if line.Port != want {
					t.Errorf("%s tunnel port = %d, want %d", mode, line.Port, want)
				}
			}
		}
		if !found {
			t.Errorf("%s has no tunnel line", mode)
		}
	}
}

func TestATypedInPortIsKeptAcrossARestartAndGoneWithTheTunnel(t *testing.T) {
	t.Parallel()
	e := loopbackEngine(t)
	clientPriv, clientPub, _ := tunnel.GenerateKey()
	importConf(t, e, newVPNServer(t, clientPub), clientPriv)
	if err := setForwarded(e, 41000); err != nil {
		t.Fatal(err)
	}
	dir := e.dir
	e.Shutdown()
	e, err := open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	if st, _ := e.vpn.StatusFor(paths.Tunnel("lo"), time.Now()); st.ForwardedPort != 41000 {
		t.Fatalf("after a restart the port is %d, want 41000", st.ForwardedPort)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "settings.json")); strings.Contains(string(b), "forwardedPort") {
		t.Fatalf("the port is in the settings: %s", b)
	}
	p, _ := json.Marshal(map[string]string{"iface": "lo"})
	if _, err := e.Call(nil, "removeTunnel", p); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.vpn.StatusFor(paths.Tunnel("lo"), time.Now()); ok {
		t.Fatal("the tunnel is still there")
	}
}

func TestForwardedPortsOutOfRangeOrWithoutATunnelAreRefused(t *testing.T) {
	t.Parallel()
	e := loopbackEngine(t)
	if err := setForwarded(e, 41000); err == nil || !strings.Contains(err.Error(), "no imported VPN tunnel") {
		t.Fatalf("a port without a tunnel: %v", err)
	}
	clientPriv, clientPub, _ := tunnel.GenerateKey()
	importConf(t, e, newVPNServer(t, clientPub), clientPriv)
	for _, bad := range []int{-1, 65536} {
		if err := setForwarded(e, bad); err == nil {
			t.Fatalf("port %d accepted", bad)
		}
	}
}

func TestAPIATunnelTakesNoTypedInPort(t *testing.T) {
	e := piaEngine(t, vpntest.NewPIA(t, false, 1))
	setPIA(t, e, "p0123456", "right")
	waitTunnelUp(t, e)
	if err := setForwarded(e, 41000); err == nil || !strings.Contains(err.Error(), "PIA") {
		t.Fatalf("a port for a PIA tunnel: %v", err)
	}
}
