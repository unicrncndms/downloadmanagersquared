package engine

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"downloadmanagersquared/engine/internal/paths"
	"downloadmanagersquared/engine/internal/tunnel"
)

// The update check and install take the main path of the HTTP VPN mode, as
// downloads do: the interface's client when the mode is off, the tunnel's under
// VPN only, and no request at all while no tunnel is up.
func TestUpdateCheckUsesTheMainPathsClient(t *testing.T) {
	e := loopbackEngine(t)
	e.mu.Lock()
	e.settings.VPNHTTP = paths.Off
	e.mu.Unlock()
	want := e.Paths(paths.Off)
	got := e.updateClient()
	if len(want) == 0 || got != want[0].Client {
		t.Fatalf("off: the check's client is not the main path's (%d paths)", len(want))
	}

	e.mu.Lock()
	e.settings.VPNHTTP = paths.VPNOnly
	e.mu.Unlock()
	if got := e.updateClient(); got != nil {
		t.Fatal("VPN only without a tunnel: selected a client")
	}

	clientPriv, clientPub, _ := tunnel.GenerateKey()
	importConf(t, e, newVPNServer(t, clientPub), clientPriv)
	waitTunnelUp(t, e)
	tun := e.Paths(paths.VPNOnly)
	got = e.updateClient()
	if len(tun) == 0 || tun[0].ID != paths.Tunnel("lo") || got != tun[0].Client {
		t.Fatalf("VPN only: the check's client is not the tunnel's")
	}
}

// A release engine asks GitHub once a day and shows a newer release in its
// state; a restart keeps the answer without asking again.
func TestUpdateNoticeOncePerDay(t *testing.T) {
	var asked atomic.Int32
	latest := "v0.9.0"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		w.Write([]byte(`{"tag_name":"` + latest + `","html_url":"https://github.com/o/r/releases/tag/` + latest + `"}`))
	}))
	defer srv.Close()
	dir := t.TempDir()
	pathSelections := 0
	connected := false
	client := func() *http.Client {
		pathSelections++
		if !connected {
			return nil
		}
		return srv.Client()
	}
	u := newUpdateState(dir, "0.8.0", srv.URL, client, func() {})
	now := time.Now()
	u.checkUpdate(now)
	if u.view() != nil || asked.Load() != 0 || pathSelections != 1 {
		t.Fatal("the check with no path should have skipped the request")
	}
	connected = true
	u.checkUpdate(now)
	for deadline := time.Now().Add(5 * time.Second); u.view() == nil; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the check didn't finish")
		}
	}
	u.checkUpdate(now.Add(time.Hour)) // not a day yet
	if n := asked.Load(); n != 1 || pathSelections != 2 {
		t.Fatalf("asked %d times through %d path selections, want one request and two selections", n, pathSelections)
	}
	if view := u.view(); view == nil || view.Version != "0.9.0" {
		t.Fatalf("Update = %+v, want 0.9.0", view)
	}

	// After a restart: the notice stays, and GitHub isn't asked.
	reopened := newUpdateState(dir, "0.8.0", srv.URL, client, func() {})
	reopened.checkUpdate(now.Add(2 * time.Hour))
	if view := reopened.view(); view == nil || view.Version != "0.9.0" || asked.Load() != 1 || pathSelections != 2 {
		t.Fatalf("after restart: Update = %+v, asked %d times through %d path selections", view, asked.Load(), pathSelections)
	}

	// Once updated to that release, the notice goes.
	current := newUpdateState(dir, "0.9.0", srv.URL, client, func() {})
	if view := current.view(); view != nil {
		t.Fatalf("same version: Update = %+v, want none", view)
	}
}

// Development builds never ask GitHub.
func TestUpdateDevBuildNeverAsks(t *testing.T) {
	client := func() *http.Client {
		t.Error("a dev build selected a client to ask GitHub")
		return nil
	}
	u := newUpdateState(t.TempDir(), "dev", "", client, func() {})
	u.checkUpdate(time.Now())
}

// An update or Quit asks first only from 1 GiB to download again, and says
// how much and of what.
func TestARestartCostWarnsFrom1GiB(t *testing.T) {
	t.Parallel()
	if w := (RestartCost{Bytes: 1<<30 - 1, Names: []string{"a.zip"}}).Warning("Updating now"); w != "" {
		t.Fatalf("under 1 GiB: %q", w)
	}
	w := RestartCost{Bytes: 3 << 30, Names: []string{"a.zip", "b.7z"}}.Warning("Updating now")
	if want := "Updating now means downloading 3.2 GB again (a.zip, b.7z), because their extraction can't continue after a restart."; w != want {
		t.Fatalf("got %q, want %q", w, want)
	}
}
