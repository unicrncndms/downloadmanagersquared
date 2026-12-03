package engine

import (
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
