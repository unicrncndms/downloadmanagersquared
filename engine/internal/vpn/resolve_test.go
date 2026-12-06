package vpn

import (
	"testing"
	"time"

	"downloadmanagersquared/engine/internal/paths"
	"downloadmanagersquared/engine/internal/vpn/vpntest"
)

func TestExtraResolveRotationIntervals(t *testing.T) {
	t.Parallel()
	f := vpntest.NewPIA(t, true, 4)
	r := piaRig(t, f)
	r.ifaces[0].PIATunnels = 3
	r.tick(time.Now())
	if err := r.SetPIA("p0123456", "right"); err != nil {
		t.Fatal(err)
	}
	first, extra, other := paths.Tunnel("lo"), paths.TunnelSlot("lo", 2), paths.TunnelSlot("lo", 3)
	up := func(id string) Tunnel {
		t.Helper()
		u, ok := r.Up(id)
		if !ok {
			t.Fatalf("%s is down", id)
		}
		return u
	}
	waitUp := func() {
		t.Helper()
		waitFor(t, "three PIA tunnels", 10*time.Second, func() bool {
			r.tick(time.Now())
			return len(r.UpPaths()) == 3 && f.Binds.Load() != 0
		})
	}
	waitUp()
	firstStart, otherStart := up(first), up(other)
	before, _ := r.StatusFor(extra, time.Now())
	base := time.Now()
	const a, b = "one.test", "two.test"
	fail := func(id string, gen int, host string, offset time.Duration, want bool) {
		t.Helper()
		if got := r.ResolveOutcome(id, gen, host, false, true, base.Add(offset)); got != want {
			t.Fatalf("failure on %s for %s at %s: retry = %v, want %v", id, host, offset, got, want)
		}
	}
	gen := up(extra).Gen
	fail(first, firstStart.Gen, a, 0, false)
	fail(first, firstStart.Gen, a, 0, false)
	fail(extra, gen, a, 0, false)
	fail(extra, gen, b, 0, false)
	r.ResolveOutcome(extra, gen, a, true, false, base)
	fail(extra, gen, a, 0, false)
	fail(extra, gen, a, 0, true)
	if _, ok := r.Up(extra); ok {
		t.Fatal("the old device is still available")
	}
	fail(extra, gen, b, 0, true) // a down path retries without counting
	waitUp()
	after, _ := r.StatusFor(extra, time.Now())
	if after.Gen == gen || after.Server == before.Server || after.Note != "Switched server: resolves failed twice for "+a {
		t.Fatalf("path after switching from %+v: %+v", before, after)
	}
	if up(first).Port != 47000 || up(first).Client != firstStart.Client || up(other).Client != otherStart.Client {
		t.Fatal("rotation changed an unaffected path or the forwarded port")
	}
	if keys := f.Keys.Load(); keys != 4 {
		t.Fatalf("registered %d keys, want just one new registration", keys)
	}

	gen = up(extra).Gen
	fail(extra, before.Gen, b, 0, true) // a late outcome is also ignored
	fail(extra, gen, b, resolveSwitchInterval-time.Nanosecond, false)
	fail(extra, gen, b, resolveSwitchInterval, true)
	waitUp()
	back, _ := r.StatusFor(extra, time.Now())
	if back.Server != before.Server {
		t.Fatalf("the old server %s should be eligible again, on %s", before.Server, back.Server)
	}

	gen = up(extra).Gen
	fail(extra, gen, a, 20*time.Minute, false)
	fail(extra, gen, a, resolveHostCooldown-time.Nanosecond, false)
	fail(extra, gen, a, resolveHostCooldown, true)
}

func TestExtraResolveKeepsTunnelWhenNoOtherServerIsFree(t *testing.T) {
	t.Parallel()
	r := piaRig(t, vpntest.NewPIA(t, false, 2))
	r.ifaces[0].PIATunnels = 2
	r.tick(time.Now())
	if err := r.SetPIA("p0123456", "right"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "both PIA tunnels", 10*time.Second, func() bool {
		r.tick(time.Now())
		return len(r.UpPaths()) == 2
	})
	id := paths.TunnelSlot("lo", 2)
	start, _ := r.Up(id)
	for range 2 {
		if r.ResolveOutcome(id, start.Gen, "host.test", false, true, time.Now()) {
			t.Fatal("retired the extra before an alternative was available")
		}
	}
	if current, up := r.Up(id); !up || current.Gen != start.Gen {
		t.Fatal("the extra tunnel was disturbed")
	}
}

func TestExtraResolveKeepsTheLastUsableVPNPath(t *testing.T) {
	t.Parallel()
	r := piaRig(t, vpntest.NewPIA(t, false, 3))
	r.ifaces[0].PIATunnels = 2
	r.tick(time.Now())
	if err := r.SetPIA("p0123456", "right"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "both PIA tunnels", 10*time.Second, func() bool {
		r.tick(time.Now())
		return len(r.UpPaths()) == 2
	})
	r.mu.Lock()
	r.stopLocked(r.tunnels[paths.Tunnel("lo")])
	r.mu.Unlock()
	id := paths.TunnelSlot("lo", 2)
	start, _ := r.Up(id)
	for range 2 {
		if r.ResolveOutcome(id, start.Gen, "host.test", false, true, time.Now()) {
			t.Fatal("retired the only usable VPN path")
		}
	}
	if current, up := r.Up(id); !up || current.Gen != start.Gen {
		t.Fatal("the last usable VPN path was disturbed")
	}
}
