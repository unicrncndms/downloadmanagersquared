package vpn

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"downloadmanagersquared/engine/internal/netif"
	"downloadmanagersquared/engine/internal/paths"
	"downloadmanagersquared/engine/internal/pia"
	"downloadmanagersquared/engine/internal/tunnel"
	"downloadmanagersquared/engine/internal/vpn/vpntest"
)

func piaRig(t *testing.T, f *vpntest.PIA, ids ...string) *rig {
	t.Helper()
	return newRig(t, Options{PIA: f.API, PIARegion: "nl"}, ids...)
}

func TestPIALoginGivesEveryInterfaceATunnel(t *testing.T) {
	t.Parallel()
	f := vpntest.NewPIA(t, false, 1)
	r := piaRig(t, f)
	r.tick(time.Now())
	if err := r.SetPIA("p0123456", "right"); err != nil {
		t.Fatal(err)
	}
	r.waitUp(t)
	if s := r.status(t, "lo", time.Now()); s.Provider != "pia" || s.State != "up" {
		t.Fatalf("PIA tunnel %+v", s)
	}
	if v := r.PIA(); v.State != "ok" || v.Region != "Netherlands" || !v.Configured {
		t.Fatalf("PIA shown as %+v", v)
	}
	// The login is kept encrypted.
	b, _ := os.ReadFile(filepath.Join(r.dir, "pia.dat"))
	if len(b) == 0 || bytes.Contains(b, []byte("right")) {
		t.Fatal("pia.dat is missing or holds the password in the clear")
	}
}

// PIA gives an account one peer IP per server, so two tunnels on one server
// steal it from each other and only the newest carries traffic.
func TestPIATunnelsOfTwoInterfacesEachCarryTraffic(t *testing.T) {
	t.Parallel()
	f := vpntest.NewPIA(t, false, 2)
	r := piaRig(t, f, "lo", "lo2")
	r.tick(time.Now())
	if err := r.SetPIA("p0123456", "right"); err != nil {
		t.Fatal(err)
	}
	r.waitUp(t, "lo", "lo2")
	for _, id := range []string{"lo", "lo2"} {
		up, _ := r.Up(paths.Tunnel(id))
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		req, _ := http.NewRequestWithContext(ctx, http.MethodHead, "http://203.0.113.1/", nil)
		resp, err := up.Client.Do(req)
		cancel()
		if err != nil {
			t.Fatalf("the tunnel of %s carries no traffic: %v", id, err)
		}
		resp.Body.Close()
	}
}

func TestPIATunnelsComeBackAfterARestart(t *testing.T) {
	t.Parallel()
	f := vpntest.NewPIA(t, false, 1)
	r := piaRig(t, f)
	r.tick(time.Now())
	if err := r.SetPIA("p0123456", "right"); err != nil {
		t.Fatal(err)
	}
	r.waitUp(t)
	r.Close()

	if p := r.open(t); len(p) != 0 {
		t.Fatalf("problems after the restart: %v", p)
	}
	r.waitUp(t)
	if f.Keys.Load() < 2 {
		t.Fatalf("after the restart %d keys were registered in all, want a fresh one", f.Keys.Load())
	}
}

func TestAnUnreadablePIALoginIsSetAside(t *testing.T) {
	t.Parallel()
	r := newRig(t, Options{})
	os.WriteFile(filepath.Join(r.dir, "pia.dat"), []byte("not sealed"), 0o600)
	p := r.open(t)
	if len(p) != 1 || p[0].Iface != "" {
		t.Fatalf("problems %v, want the PIA login", p)
	}
	if r.PIA().Configured {
		t.Fatal("an unreadable login was loaded")
	}
	if _, err := os.Stat(filepath.Join(r.dir, "pia.dat.broken")); err != nil {
		t.Fatal(err)
	}
}

func TestInterfacesStartingTogetherShareOneLogin(t *testing.T) {
	t.Parallel()
	f := vpntest.NewPIA(t, false, 3) // a server each
	r := piaRig(t, f, "lo", "wifi", "eth")
	r.tick(time.Now())
	if err := r.SetPIA("p0123456", "right"); err != nil {
		t.Fatal(err)
	}
	r.waitUp(t, "lo", "wifi", "eth")
	if n := f.Logins.Load(); n != 1 {
		t.Fatalf("%d logins for three interfaces starting together, want 1", n)
	}
}

func TestNoPIATunnelIsAddedAfterClose(t *testing.T) {
	t.Parallel()
	f := vpntest.NewPIA(t, false, 1)
	r := piaRig(t, f)
	r.tick(time.Now())
	if err := r.SetPIA("p0123456", "right"); err != nil {
		t.Fatal(err)
	}
	r.waitUp(t)
	r.Close()
	r.Tick(time.Now(), r.ifaces) // a Tick that comes after Close must not make a tunnel (and its listener) again
	r.Wait()
	r.mu.Lock()
	n := len(r.tunnels)
	r.mu.Unlock()
	if n != 0 {
		t.Fatalf("%d tunnels after Close, want none", n)
	}
}

func TestRefusedPIALoginWaitsForTheUser(t *testing.T) {
	t.Parallel()
	f := vpntest.NewPIA(t, false, 1)
	r := piaRig(t, f)
	r.tick(time.Now())
	if err := r.SetPIA("p0123456", "wrong"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the login to be refused", 10*time.Second, func() bool {
		r.tick(time.Now())
		return r.PIA().State == "login-failed"
	})
	n := f.Logins.Load()
	for range 3 {
		r.tick(time.Now().Add(time.Hour))
	}
	if f.Logins.Load() != n {
		t.Fatalf("kept logging in with a refused password: %d tries", f.Logins.Load())
	}
	f.Password = "wrong" // the user fixes it on PIA's side and saves again
	if err := r.SetPIA("p0123456", "wrong"); err != nil {
		t.Fatal(err)
	}
	r.waitUp(t)
}

func TestPIATunnelForwardsAPortAndBindsItEveryFifteenMinutes(t *testing.T) {
	t.Parallel()
	f := vpntest.NewPIA(t, true, 1)
	r := piaRig(t, f)
	r.tick(time.Now())
	if err := r.SetPIA("p0123456", "right"); err != nil {
		t.Fatal(err)
	}
	r.waitUp(t) // asked for a port as soon as it is up
	start := time.Now()
	if s := r.status(t, "lo", start); s.Incoming != "reachable" {
		t.Fatalf("tunnel with a forwarded port shown as %q", s.Incoming)
	}
	if up, _ := r.Up(paths.Tunnel("lo")); up.Port != 47000 {
		t.Fatalf("torrents would listen on %d, want 47000", up.Port)
	}

	// PIA drops a port that isn't bound again within 15 minutes.
	r.tick(start.Add(5 * time.Minute))
	if f.Binds.Load() != 1 {
		t.Fatalf("bound again after 5 minutes (%d binds)", f.Binds.Load())
	}
	for i := 1; i <= 5; i++ { // over an hour
		r.tick(start.Add(time.Duration(i) * 15 * time.Minute))
	}
	if f.Binds.Load() != 6 || f.Signatures.Load() != 1 {
		t.Fatalf("an hour later: %d binds, %d signatures; want a bind every 15 minutes on one signature", f.Binds.Load(), f.Signatures.Load())
	}
	at := start.Add(75 * time.Minute)
	if s := r.status(t, "lo", at); s.Incoming != "reachable" {
		t.Fatalf("after an hour the tunnel is %q", s.Incoming)
	}
	// Unbound for 20 minutes, it no longer counts as reachable.
	if s := r.status(t, "lo", at.Add(20*time.Minute)); s.Incoming == "reachable" {
		t.Fatal("still reachable 20 minutes after the last bind")
	}
}

func TestPIARegionWithoutForwardingIsOutgoingOnly(t *testing.T) {
	t.Parallel()
	f := vpntest.NewPIA(t, false, 1)
	r := piaRig(t, f)
	r.tick(time.Now())
	if err := r.SetPIA("p0123456", "right"); err != nil {
		t.Fatal(err)
	}
	r.waitUp(t)
	r.tick(time.Now())
	if f.Signatures.Load() != 0 {
		t.Fatal("asked a region without port forwarding for a port")
	}
	if s := r.status(t, "lo", time.Now()); s.Incoming != "outgoing" {
		t.Fatalf("tunnel in a region without forwarding shown as %q", s.Incoming)
	}
	if up, ok := r.Up(paths.Tunnel("lo")); !ok || up.Port != 0 {
		t.Fatalf("a tunnel without a forwarded port: up %v, port %d", ok, up.Port)
	}
}

func TestChangingThePIARegionReconnects(t *testing.T) {
	t.Parallel()
	f := vpntest.NewPIA(t, false, 1)
	r := piaRig(t, f)
	r.tick(time.Now())
	if err := r.SetPIA("p0123456", "right"); err != nil {
		t.Fatal(err)
	}
	r.waitUp(t)
	first, _ := r.Up(paths.Tunnel("lo"))
	r.SetPIARegion("nl") // even the same one: the user asked to reconnect
	if _, ok := r.Up(paths.Tunnel("lo")); ok {
		t.Fatal("the tunnel stayed up across a region change")
	}
	r.waitUp(t)
	if again, _ := r.Up(paths.Tunnel("lo")); again.Gen == first.Gen || f.Keys.Load() < 2 {
		t.Fatalf("after the region change: generation %d (was %d), %d keys", again.Gen, first.Gen, f.Keys.Load())
	}
}

func TestAnImportedConfigWinsOverPIAAndRemovingItHandsBack(t *testing.T) {
	t.Parallel()
	f := vpntest.NewPIA(t, false, 1)
	r := piaRig(t, f)
	r.tick(time.Now())
	if err := r.SetPIA("p0123456", "right"); err != nil {
		t.Fatal(err)
	}
	r.waitUp(t)

	priv, pub, _ := tunnel.GenerateKey()
	if err := r.Import("lo", vpntest.NewServer(t, pub).Conf(priv)); err != nil {
		t.Fatal(err)
	}
	r.waitUp(t)
	if s := r.status(t, "lo", time.Now()); s.Provider != "conf" {
		t.Fatalf("with an imported config the tunnel is %q's", s.Provider)
	}
	keys := f.Keys.Load()
	r.tick(time.Now().Add(time.Hour))
	if f.Keys.Load() != keys {
		t.Fatal("PIA registered a key for an interface that has its own config")
	}

	if err := r.Remove("lo"); err != nil {
		t.Fatal(err)
	}
	r.waitUp(t)
	if s := r.status(t, "lo", time.Now()); s.Provider != "pia" {
		t.Fatalf("after removing the config the tunnel is %q's, want PIA's again", s.Provider)
	}
}

func TestALostPIATunnelSaysNothingAboutExpiredConfigs(t *testing.T) {
	t.Parallel()
	f := vpntest.NewPIA(t, false, 1)
	f.Unanswering = true
	r := piaRig(t, f)
	r.tick(time.Now())
	if err := r.SetPIA("p0123456", "right"); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	r.tick(now) // started, never answered
	r.tick(now.Add(tunnelGrace + time.Second))
	s := r.status(t, "lo", time.Now())
	if s.State != "down" || s.Err != "the VPN server doesn't answer" {
		t.Fatalf("lost PIA tunnel: %q, %q; want down, saying only that the server doesn't answer", s.State, s.Err)
	}
}

// A measurement in which no region answered is not kept, so the next start
// measures again instead of failing for the whole cache life.
func TestAnEmptyLatencyMeasurementIsNotKept(t *testing.T) {
	t.Parallel()
	r := newRig(t, Options{})
	a := &account{}
	if _, err := r.pia.spread(context.Background(), a, []pia.Region{{ID: "x"}}, r.ifaces[0].Binding, nil); err == nil {
		t.Fatal("spread succeeded with no region answering")
	}
	if a.latency != nil {
		t.Fatalf("an empty measurement was kept: %v", a.latency)
	}
}

// Interfaces that start together measure the regions once.
func TestPIAStartsTogetherProbeTheRegionsOnce(t *testing.T) {
	t.Parallel()
	f := vpntest.NewPIA(t, false, 2)
	r := newRig(t, Options{PIA: f.API}, "lo", "lo2")
	r.tick(time.Now())
	if err := r.SetPIA("p0123456", "right"); err != nil {
		t.Fatal(err)
	}
	r.waitUp(t, "lo", "lo2")
	if n := f.Probes.Load(); n != 1 {
		t.Fatalf("%d region probes, want 1", n)
	}
}

func TestRetriesStartAtFiveSecondsAndBackOffToThirty(t *testing.T) {
	old := jitter
	jitter = func() float64 { return 0.5 } // no jitter
	defer func() { jitter = old }()
	te := &entry{}
	var got []time.Duration
	for range 6 {
		got = append(got, te.nextRetry())
	}
	want := []time.Duration{5, 10, 20, 30, 30, 30}
	for i, w := range want {
		if got[i] != w*time.Second {
			t.Fatalf("retry delays %v, want %v seconds", got, want)
		}
	}
	jitter = func() float64 { return 1 }
	if d := (&entry{}).nextRetry(); d != 6*time.Second {
		t.Fatalf("first retry with the most jitter: %v", d)
	}
}

// A region with one server and two interfaces: the second tunnel waits rather
// than take the server from the first, which would then take it back.
func TestASecondTunnelWaitsRatherThanShareAServer(t *testing.T) {
	t.Parallel()
	f := vpntest.NewPIA(t, false, 1)
	r := piaRig(t, f, "lo", "lo2")
	r.tick(time.Now())
	if err := r.SetPIA("p0123456", "right"); err != nil {
		t.Fatal(err)
	}
	var upID, waitID string
	waitFor(t, "one tunnel to come up", 30*time.Second, func() bool {
		r.tick(time.Now())
		for _, id := range []string{"lo", "lo2"} {
			if _, ok := r.Up(paths.Tunnel(id)); ok {
				upID, waitID = id, map[string]string{"lo": "lo2", "lo2": "lo"}[id]
				return true
			}
		}
		return false
	})
	first, _ := r.Up(paths.Tunnel(upID))
	for i := range 3 { // retries come and go: the first tunnel keeps its server
		r.tick(time.Now().Add(time.Duration(i+1) * time.Minute))
	}
	if again, ok := r.Up(paths.Tunnel(upID)); !ok || again.Gen != first.Gen || f.Keys.Load() != 1 {
		t.Fatalf("the first tunnel: up %v, generation %d (was %d), %d keys registered", ok, again.Gen, first.Gen, f.Keys.Load())
	}
	if s := r.status(t, waitID, time.Now()); s.State != "down" || !strings.Contains(s.Err, "Pick another region") {
		t.Fatalf("the waiting tunnel shown as %+v", s)
	}
}

// An interface with a region of its own connects there, and leaves PIA's own
// region to the others.
func TestAnInterfaceWithItsOwnRegionConnectsThere(t *testing.T) {
	t.Parallel()
	f := vpntest.NewPIA(t, false, 2)
	f.Germany = true // nl: one server, de: one server
	r := piaRig(t, f, "lo", "lo2")
	r.iface("lo2").PIARegion = "de"
	r.tick(time.Now())
	if err := r.SetPIA("p0123456", "right"); err != nil {
		t.Fatal(err)
	}
	r.waitUp(t, "lo", "lo2")
	if v := r.PIA(); v.Region != "Netherlands" {
		t.Fatalf("PIA's region shown as %q", v.Region)
	}
	lo, _ := r.Up(paths.Tunnel("lo"))
	r.SetPIARegion("nl") // PIA's own region reconnects only the tunnels that follow it
	if again, ok := r.Up(paths.Tunnel("lo2")); !ok || f.Keys.Load() != 2 {
		t.Fatalf("lo2 after PIA's region changed: up %v, %+v, %d keys", ok, again, f.Keys.Load())
	}
	r.waitUp(t, "lo")
	r.iface("lo2").PIARegion = "" // now both want nl's one server: lo keeps it
	r.tick(time.Now())
	if _, ok := r.Up(paths.Tunnel("lo2")); ok {
		t.Fatal("lo2 stayed up in Germany after its region was cleared")
	}
	for i := range 3 {
		r.tick(time.Now().Add(time.Duration(i+1) * time.Minute))
	}
	if again, ok := r.Up(paths.Tunnel("lo")); !ok || again.Gen == lo.Gen {
		t.Fatalf("lo after PIA's region change and lo2 joining nl: up %v, generation %d (was %d)", ok, again.Gen, lo.Gen)
	}
	if s := r.status(t, "lo2", time.Now()); !strings.Contains(s.Err, "Netherlands") {
		t.Fatalf("lo2 waiting for nl's server shown as %+v", s)
	}
}

func TestExtraPIATunnelFailsOverWithoutRestartingTheFirst(t *testing.T) {
	t.Parallel()
	f := vpntest.NewPIA(t, true, 3)
	f.Germany = true
	var rejected atomic.Bool
	var mu sync.Mutex
	keys := map[string]string{}
	f.BeforeKey = func(cn, pub string) bool {
		if cn != "s0.example.com" && rejected.CompareAndSwap(false, true) {
			return false
		}
		mu.Lock()
		keys[cn] = pub
		mu.Unlock()
		return true
	}
	r := piaRig(t, f)
	r.iface("lo").PIARegion = "nl"
	r.iface("lo").PIATunnels = 2
	r.tick(time.Now())
	if err := r.SetPIA("p0123456", "right"); err != nil {
		t.Fatal(err)
	}
	r.waitUp(t)
	firstID, extraID := paths.Tunnel("lo"), paths.TunnelSlot("lo", 2)
	first, _ := r.Up(firstID)
	r.tick(time.Now())
	extra, ok := r.StatusFor(extraID, time.Now())
	if !ok || extra.State != "down" || extra.Err == "" {
		t.Fatalf("extra failure was not shown on its path: %+v", extra)
	}
	r.tick(time.Now().Add(time.Minute))
	up, ok := r.Up(extraID)
	if !ok || up.Port != 0 || up.Listen != nil || up.ListenPacket != nil {
		t.Fatal("extra did not come up with a download-only stack")
	}
	extra, _ = r.StatusFor(extraID, time.Now())
	if extra.Server == "" || extra.Server == "s0.example.com" || extra.Region != "Germany" || extra.SocksPort == 0 {
		t.Fatalf("extra status: %+v", extra)
	}
	mu.Lock()
	distinct := keys["s0.example.com"] != "" && keys[extra.Server] != "" && keys["s0.example.com"] != keys[extra.Server]
	mu.Unlock()
	if !distinct {
		t.Fatal("expected independent WireGuard keys on distinct servers")
	}
	r.iface("lo").PIATunnels = 1
	r.tick(time.Now())
	again, ok := r.Up(firstID)
	if !ok || again.Gen != first.Gen || again.Client != first.Client || f.Logins.Load() != 1 {
		t.Fatal("an extra changed the first tunnel or its account token")
	}
	if got := r.UpPaths(); len(got) != 1 || got[0] != firstID {
		t.Fatalf("paths after reducing count: %v", got)
	}
}

func TestFirstPIATunnelReclaimsAServerFromAnExtra(t *testing.T) {
	t.Parallel()
	f := vpntest.NewPIA(t, false, 2)
	r := piaRig(t, f, "lo", "lo2")
	r.iface("lo").PIATunnels = 2
	r.iface("lo2").Usable = false
	r.tick(time.Now())
	if err := r.SetPIA("p0123456", "right"); err != nil {
		t.Fatal(err)
	}
	r.waitUp(t)
	r.tick(time.Now())
	extraID := paths.TunnelSlot("lo", 2)
	if _, ok := r.Up(extraID); !ok {
		t.Fatal("extra did not take the second server")
	}
	first, _ := r.Up(paths.Tunnel("lo"))
	r.iface("lo2").Usable = true
	r.tick(time.Now())
	if _, ok := r.Up(extraID); ok {
		t.Fatal("extra did not yield its server")
	}
	r.tick(time.Now().Add(time.Minute))
	if _, ok := r.Up(paths.Tunnel("lo2")); !ok {
		t.Fatal("the new first tunnel did not claim the server")
	}
	r.tick(time.Now().Add(2 * time.Minute))
	if extra, _ := r.StatusFor(extraID, time.Now()); !strings.Contains(extra.Err, "no free PIA server") {
		t.Fatalf("exhausted extra status: %+v", extra)
	}
	if again, ok := r.Up(paths.Tunnel("lo")); !ok || again.Client != first.Client {
		t.Fatal("the original first tunnel changed")
	}
}

func TestRetiringPIAStartHoldsItsServerUntilRegistrationReturns(t *testing.T) {
	t.Parallel()
	f := vpntest.NewPIA(t, false, 2)
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	var extraCalls atomic.Int32
	f.BeforeKey = func(cn, _ string) bool {
		if cn == "s1.example.com" && extraCalls.Add(1) == 1 {
			close(entered)
			<-release
		}
		return true
	}
	r := piaRig(t, f)
	r.iface("lo").PIATunnels = 2
	r.tick(time.Now())
	if err := r.SetPIA("p0123456", "right"); err != nil {
		t.Fatal(err)
	}
	r.Wait()
	r.Tick(time.Now(), r.ifaces)
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("extra did not start registration")
	}
	extraID := paths.TunnelSlot("lo", 2)
	r.iface("lo").PIATunnels = 1
	r.Tick(time.Now(), r.ifaces)
	if _, ok := r.StatusFor(extraID, time.Now()); ok {
		t.Fatal("retired slot is still configured")
	}
	r.iface("lo").PIATunnels = 2
	r.Tick(time.Now(), r.ifaces)
	waitFor(t, "replacement to see the held server", 5*time.Second, func() bool {
		st, _ := r.StatusFor(extraID, time.Now())
		return strings.Contains(st.Err, "no free PIA server")
	})
	if calls := extraCalls.Load(); calls != 1 {
		t.Fatalf("extra registrations before the old one finished: %d", calls)
	}
	unblock()
	r.Wait()
	if _, ok := r.Up(extraID); ok {
		t.Fatal("retired start published over its replacement")
	}
	r.tick(time.Now().Add(time.Minute))
	if _, ok := r.Up(extraID); !ok {
		t.Fatal("replacement did not use the released server")
	}
}

func TestUnconfirmedPIARegistrationExpiresOrClearsOnPathRemoval(t *testing.T) {
	t.Parallel()
	t.Run("expiry", func(t *testing.T) {
		testUnconfirmedPIARegistration(t, false, piaUnconfirmedLife+time.Second)
	})
	t.Run("path removal", func(t *testing.T) {
		testUnconfirmedPIARegistration(t, true, time.Minute)
	})
}

func testUnconfirmedPIARegistration(t *testing.T, removePath bool, advance time.Duration) {
	t.Helper()
	f := vpntest.NewPIA(t, false, 2)
	f.UnconfirmedKey = func(cn string) bool { return cn == "s1.example.com" && f.Keys.Load() == 2 }
	r := piaRig(t, f, "lo", "lo2")
	r.iface("lo").PIATunnels = 2
	r.iface("lo2").Usable = false
	r.tick(time.Now())
	if err := r.SetPIA("p0123456", "right"); err != nil {
		t.Fatal(err)
	}
	r.Wait()
	r.tick(time.Now())
	extra, _ := r.StatusFor(paths.TunnelSlot("lo", 2), time.Now())
	if extra.State != "down" || extra.Err == "" || f.Keys.Load() != 2 {
		t.Fatalf("unconfirmed registration: %+v, %d accepted keys", extra, f.Keys.Load())
	}
	first, ok := r.Up(paths.Tunnel("lo"))
	if !ok {
		t.Fatal("the first tunnel lost service")
	}
	r.iface("lo2").Usable = true
	r.tick(time.Now())
	second := r.status(t, "lo2", time.Now())
	if !strings.Contains(second.Err, "did not confirm") || f.Keys.Load() != 2 {
		t.Fatalf("another path tried an unconfirmed server: %+v, %d accepted keys", second, f.Keys.Load())
	}
	if removePath {
		r.iface("lo").PIATunnels = 1
	}
	r.tick(time.Now().Add(advance))
	if _, ok := r.Up(paths.Tunnel("lo2")); !ok {
		t.Fatalf("another path could not use the released server: %+v", r.status(t, "lo2", time.Now()))
	}
	if current, ok := r.Up(paths.Tunnel("lo")); !ok || current.Client != first.Client {
		t.Fatal("the first tunnel restarted or lost service")
	}
}

func TestPickExtraRegionWithoutAnyLatencyStillTakesAFreeRegion(t *testing.T) {
	a, b, c := pia.Region{ID: "a"}, pia.Region{ID: "b"}, pia.Region{ID: "c"}
	// Nothing answered the probes (a slow tether): the first free region, not an error.
	if r, ok := pickExtraRegion([]pia.Region{a, b, c}, nil, nil, false); !ok || r.ID != "a" {
		t.Fatalf("got %v %v, want region a", r.ID, ok)
	}
	// Under AutoRegion one no tunnel is in comes first.
	if r, ok := pickExtraRegion([]pia.Region{a, b, c}, nil, map[string]bool{"a": true}, true); !ok || r.ID != "b" {
		t.Fatalf("got %v %v, want region b", r.ID, ok)
	}
	// An answer still ranks: the nearest wins.
	lat := map[string]time.Duration{"b": 50 * time.Millisecond, "c": 10 * time.Millisecond}
	if r, ok := pickExtraRegion([]pia.Region{a, b, c}, lat, nil, false); !ok || r.ID != "c" {
		t.Fatalf("got %v %v, want region c", r.ID, ok)
	}
	if _, ok := pickExtraRegion(nil, nil, nil, true); ok {
		t.Fatal("no eligible region must stay an error")
	}
}

func TestPickRegionFollowsTheRules(t *testing.T) {
	de, us, nl := pia.Region{ID: "de", Country: "DE"}, pia.Region{ID: "us", Country: "US"}, pia.Region{ID: "nl", Country: "NL"}
	all := []pia.Region{us, de, nl}
	first := func(set []pia.Region, _ bool) (pia.Region, bool) {
		if len(set) == 0 {
			return pia.Region{}, false
		}
		return set[0], true
	}
	if r, ok := pickRegion(pia.Rules{}, all, first); !ok || r.ID != "us" {
		t.Fatalf("no rules: %v %v", r.ID, ok)
	}
	if r, ok := pickRegion(pia.Rules{Prefer: []string{"NL"}}, all, first); !ok || r.ID != "nl" {
		t.Fatalf("prefer: %v %v", r.ID, ok)
	}
	if r, ok := pickRegion(pia.Rules{Avoid: []string{"us"}}, all, first); !ok || r.ID != "de" {
		t.Fatalf("avoid: %v %v", r.ID, ok)
	}
	if _, ok := pickRegion(pia.Rules{Avoid: []string{"US", "DE", "NL"}}, all, first); ok {
		t.Fatal("every region avoided must stay an error")
	}
	// A preferred set the pick refuses: the allowed regions are tried.
	refuse := func(set []pia.Region, preferred bool) (pia.Region, bool) {
		if preferred {
			return pia.Region{}, false
		}
		return first(set, false)
	}
	if r, ok := pickRegion(pia.Rules{Prefer: []string{"NL"}}, all, refuse); !ok || r.ID != "us" {
		t.Fatalf("preferred used up: %v %v", r.ID, ok)
	}
}

func TestEmptyLatencyResultsBackOff(t *testing.T) {
	var calls int
	p := &piaProvider{latencies: func(context.Context, []pia.Region, pia.Dial) map[string]time.Duration {
		calls++
		return map[string]time.Duration{}
	}}
	a := &account{}
	b := new(netif.Binding)
	measure := func(b *netif.Binding) { p.measureExtras(t.Context(), a, nil, "lo", b) }
	// Each step: age the sample by its keep time, so the next call re-measures.
	for i, want := range []time.Duration{5 * time.Second, 15 * time.Second, time.Minute, 5 * time.Minute, 5 * time.Minute} {
		measure(b)
		measure(b) // same instant: shared, no new probe
		if calls != i+1 {
			t.Fatalf("step %d: %d probes", i, calls)
		}
		s := a.extraLatencies["lo"]
		if got := emptyLife(s.empties); got != want {
			t.Fatalf("after %d misses the keep time is %v, want %v", s.empties, got, want)
		}
		s.at = time.Now().Add(-want + time.Second) // just short of it: still kept
		a.extraLatencies["lo"] = s
		measure(b)
		if calls != i+1 {
			t.Fatalf("step %d: re-probed before %v", i, want)
		}
		s.at = time.Now().Add(-want - time.Second)
		a.extraLatencies["lo"] = s
	}
	// A new binding (the interface set changed) starts over.
	measure(b)
	if s := a.extraLatencies["lo"]; s.empties != 6 {
		t.Fatalf("empties %d, want 6", s.empties)
	}
	measure(new(netif.Binding))
	if s := a.extraLatencies["lo"]; s.empties != 1 {
		t.Fatalf("a new binding did not reset the count: %d", s.empties)
	}
	// An answer resets it too.
	p.latencies = func(context.Context, []pia.Region, pia.Dial) map[string]time.Duration {
		return map[string]time.Duration{"x": time.Millisecond}
	}
	s := a.extraLatencies["lo"]
	s.at = time.Now().Add(-time.Hour)
	a.extraLatencies["lo"] = s
	p.measureExtras(t.Context(), a, nil, "lo", s.binding)
	if a.extraLatencies["lo"].empties != 0 {
		t.Fatal("success did not reset the count")
	}
}
