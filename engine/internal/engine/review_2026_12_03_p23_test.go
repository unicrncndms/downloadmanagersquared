package engine

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	"downloadmanagersquared/engine/internal/download"
	"downloadmanagersquared/engine/internal/torrent"
)

func rwBlock(t *testing.T, path string) {
	t.Helper()
	_ = os.Remove(path)
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestReview13SettingsSaveFailureIsReported(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	e, err := open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	rwBlock(t, filepath.Join(dir, "settings.json"))
	if _, err := e.Call(nil, "setSettings", []byte(`{"speedUnit":"bits"}`)); err == nil {
		t.Fatal("setSettings reported success though settings.json could not be written")
	}
}

func TestReview69StepBackRetryAfterFailedSaveWrites(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	e, err := open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	path := filepath.Join(dir, "stepbacks.json")
	rwBlock(t, path)
	body := []byte(`{"stepBacks":{"site.test":2}}`)
	if _, err := e.Call(nil, "stepBacks", body); err == nil {
		t.Fatal("first call: want the write error")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	_, _ = e.Call(nil, "stepBacks", body) // writes work again: the same map is sent again
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("retry with a writable folder left no stepbacks.json: %v", err)
	}
}

func TestReview66ForgetInterfaceReportsTunnelRemovalFailure(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	e, err := open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	td := filepath.Join(dir, "tunnels")
	if err := os.MkdirAll(td, 0o755); err != nil {
		t.Fatal(err)
	}
	conf := filepath.Join(td, hex.EncodeToString([]byte("lo"))+".conf")
	f, err := os.Create(conf) // open without delete sharing: Windows refuses to remove it
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	_, err = e.Call(nil, "forgetInterface", []byte(`{"id":"lo"}`))
	if _, serr := os.Stat(conf); serr != nil {
		t.Fatalf("setup: the config was removed, so the lock did not hold: %v", serr)
	}
	if err == nil {
		t.Fatal("forgetInterface reported success though the tunnel config could not be removed")
	}
}

func TestReview34VPNWaitClearedWhenTorrentMoves(t *testing.T) {
	t.Parallel()
	e, err := open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	id, err := e.Add(AddRequest{URL: testMagnet, VPN: "vpn"})
	if err != nil {
		t.Fatal(err)
	}
	j, _ := e.queue.Get(id)
	j.(*torrent.Torrent).PauseForVPN()
	if !j.(*torrent.Torrent).WaitingForVPN() {
		t.Fatal("setup: torrent not waiting for the VPN")
	}
	if _, err := e.Call(nil, "setSettings", []byte(`{"vpnTorrent":"off"}`)); err != nil {
		t.Fatal(err)
	}
	nj, err := e.queue.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	st := nj.(*torrent.Torrent).State()
	if st.Status == download.StatusPaused || st.Error != "" {
		t.Fatalf("after the mode change: status %q error %q, want it queued again with no wait error", st.Status, st.Error)
	}
}

func TestReview68DisconnectClearsLearningEntry(t *testing.T) {
	t.Parallel()
	e, err := open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	ff := connectExtension(t, e, fakeBrowserExe(t, "firefox.exe"), "")
	id := addPaused(t, e, ff)
	if err := e.RecordRecipe(id); err != nil {
		t.Fatal(err)
	}
	e.Disconnected(ff.conn)
	e.mu.Lock()
	_, kept := e.learning[id]
	e.mu.Unlock()
	if kept {
		t.Fatalf("learning entry for %s still holds the closed connection", id)
	}
}
