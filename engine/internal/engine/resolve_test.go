package engine

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"downloadmanagersquared/engine/internal/download"
	"downloadmanagersquared/engine/internal/paths"
	"downloadmanagersquared/engine/internal/vpn/vpntest"
)

// Use the real path generations and resolver dispatch with a local landing page.
type rotationEnv struct {
	*Engine
	client *http.Client
}

func (r rotationEnv) Paths(mode paths.Mode) []download.Iface {
	ifaces := r.Engine.Paths(mode)
	for i := range ifaces {
		ifaces[i].Client = r.client
	}
	return ifaces
}

func TestResolverOutcomesRotateOneExtraWithoutSavingTheSwitch(t *testing.T) {
	e := piaEngine(t, vpntest.NewPIA(t, true, 4))
	if _, err := e.Call(nil, "setInterface", []byte(`{"id":"lo","piaTunnels":3}`)); err != nil {
		t.Fatal(err)
	}
	setPIA(t, e, "p0123456", "right")
	waitFor(t, "three VPN paths", 10*time.Second, func() bool {
		e.tickVPN(time.Now())
		e.vpn.Wait()
		return len(e.Paths(paths.VPNOnly)) == 3
	})
	first, extra, other := paths.Tunnel("lo"), paths.TunnelSlot("lo", 2), paths.TunnelSlot("lo", 3)
	before, _ := e.vpn.StatusFor(extra, time.Now())
	checkUp := func() {
		t.Helper()
		if tn, up := e.vpn.Up(extra); !up || tn.Gen != before.Gen {
			t.Fatal("the extra rotated before its second qualifying failure")
		}
	}

	hoster := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		io.WriteString(w, "<html>landing page</html>")
	}))
	defer hoster.Close()
	add := func(id, browser string) *download.Download {
		t.Helper()
		file := hoster.URL + "/file"
		d := download.New(rotationEnv{e, hoster.Client()}, download.State{
			ID: id, URL: file, PageURL: "https://HOST.test/get", Browser: browser, Dir: e.settings.SaveDir,
			VPN: paths.VPNOnly, Size: -1, Status: download.StatusQueued, Links: map[string]*download.Link{
				first: {URL: file, Status: download.LinkReady},
				extra: {URL: file, Status: download.LinkPending},
				other: {URL: file, Status: download.LinkReady},
			},
		})
		e.queue.Add(d)
		t.Cleanup(func() { d.Stop(download.StatusPaused) })
		d.Start()
		return d
	}
	ffExe := fakeBrowserExe(t, "firefox.exe")
	ff := connectExtension(t, e, ffExe, "")
	nextFirefox := func() resolvedParams {
		t.Helper()
		select {
		case raw := <-ff.resolves:
			var req resolveReq
			if err := json.Unmarshal(raw, &req); err != nil {
				t.Fatal(err)
			}
			if req.Iface != extra || req.Attempt == "" {
				t.Fatalf("unexpected Firefox request: %+v", req)
			}
			return resolvedParams{ID: req.ID, Iface: req.Iface, Attempt: req.Attempt, Error: "the resolver window was closed"}
		case <-time.After(5 * time.Second):
			t.Fatal("Firefox did not receive a resolve")
		}
		return resolvedParams{}
	}
	ffDownload := add("firefox", ffExe)
	call(t, e, ff, "resolveFailed", nextFirefox())
	checkUp()
	ffDownload.RetryLink(extra)
	paused := nextFirefox()
	ffDownload.Stop(download.StatusPaused)
	call(t, e, ff, "resolveFailed", paused)
	checkUp()

	removed := add("removed", ffExe)
	removedAttempt := nextFirefox()
	if err := e.Remove(removed.ID(), false); err != nil {
		t.Fatal(err)
	}
	call(t, e, ff, "resolveFailed", removedAttempt)
	checkUp()

	own := &fakeOwn{}
	e.mu.Lock()
	e.own = own
	e.mu.Unlock()
	chrome := add("chromium", fakeBrowserExe(t, "chrome.exe"))
	req := own.await(t, 1)[0]
	failed := e.ownHooks().Failed
	failed(req.ID, req.Iface, req.Attempt, "the engine went away")
	checkUp()
	chrome.RetryLink(extra)
	req = own.await(t, 2)[1]
	if req.Iface != extra || req.Attempt == "" {
		t.Fatalf("unexpected Chromium request: %+v", req)
	}

	settingsFile := filepath.Join(e.dir, "settings.json")
	queueFile := filepath.Join(e.dir, "downloads", "chromium.json")
	read := func(path string) []byte {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	e.queue.Save()
	settingsBefore, queueBefore := read(settingsFile), read(queueFile)
	failed(req.ID, req.Iface, req.Attempt, "timed out")
	if _, up := e.vpn.Up(extra); up {
		t.Fatal("qualifying Firefox and Chromium outcomes did not rotate the extra")
	}
	e.queue.Save()
	if !bytes.Equal(settingsBefore, read(settingsFile)) || !bytes.Equal(queueBefore, read(queueFile)) {
		t.Fatal("switch changed persisted settings or download state")
	}

	waitFor(t, "replacement extra", 10*time.Second, func() bool {
		e.tickVPN(time.Now())
		e.vpn.Wait()
		tn, up := e.vpn.Up(extra)
		return up && tn.Gen != before.Gen
	})
	next := own.await(t, 3)[2]
	if next.ID != req.ID || next.Iface != req.Iface || next.Attempt == req.Attempt {
		t.Fatalf("unexpected replacement resolve: %+v", next)
	}
	failed(req.ID, req.Iface, req.Attempt, "timed out")
	e.mu.Lock()
	pending := e.resolves[next.ID+"|"+next.Iface].Attempt
	e.mu.Unlock()
	if pending != next.Attempt {
		t.Fatal("a stale result consumed the replacement resolve")
	}
}
