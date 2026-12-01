package torrent

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	atorrent "github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"

	"downloadmanagersquared/engine/internal/download"
)

func TestTorrentFileKeepsItsTrackersWebSeedsAndInfo(t *testing.T) {
	t.Parallel()
	sw := newSwarm(t, 0, 300<<10)
	mi := metainfo.MetaInfo{
		InfoBytes: sw.infoBytes(t),
		Announce:  "udp://tracker.example:1337/announce",
		UrlList:   []string{"https://mirror.example/file.bin"},
	}
	var buf bytes.Buffer
	if err := mi.Write(&buf); err != nil {
		t.Fatal(err)
	}
	magnet, info, err := ParseFile(buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(info, mi.InfoBytes) {
		t.Fatal("the info dict changed")
	}
	for _, want := range []string{sw.hash.HexString(), "tracker.example", "mirror.example", "dn=file.bin"} {
		if !strings.Contains(magnet, want) {
			t.Fatalf("magnet %q lacks %q", magnet, want)
		}
	}
}

// A private tracker's announce URL carries the account passkey: the saved state
// and what the UI is sent keep it out, while the torrent still announces there.
func TestTrackerPasskeyIsSealedAndNotShown(t *testing.T) {
	t.Parallel()
	sw := newSwarm(t, 0, 300<<10)
	mi := metainfo.MetaInfo{InfoBytes: sw.infoBytes(t), Announce: "https://t.example/PASSKEY/announce", UrlList: []string{"https://mirror.example/PASSKEY/f"}}
	var buf bytes.Buffer
	if err := mi.Write(&buf); err != nil {
		t.Fatal(err)
	}
	magnet, _, err := ParseFile(buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	tor := &Torrent{st: State{ID: "x", Magnet: download.Secret(magnet)}}

	saved, _ := json.Marshal(tor.State())
	if strings.Contains(string(saved), "PASSKEY") || strings.Contains(string(saved), "t.example") {
		t.Fatalf("saved state is readable: %s", saved)
	}
	url := tor.Summary().URL
	if strings.Contains(url, "PASSKEY") || strings.Contains(url, "tr=") || strings.Contains(url, "ws=") || !strings.Contains(url, sw.hash.HexString()) {
		t.Fatalf("Summary.URL %q", url)
	}
	var back State
	if err := json.Unmarshal(saved, &back); err != nil {
		t.Fatal(err)
	}
	spec, err := atorrent.TorrentSpecFromMagnetUri(string(back.Magnet))
	if err != nil || len(spec.Trackers) == 0 || !strings.Contains(spec.Trackers[0][0], "PASSKEY") {
		t.Fatalf("tracker lost after reload: %v %v", spec.Trackers, err)
	}
	if back.HasPlainMagnet() {
		t.Fatal("a sealed magnet counted as readable")
	}
}

// A state saved readable by an earlier version still loads, and says it wants saving again.
func TestReadableSavedMagnetStillLoads(t *testing.T) {
	t.Parallel()
	var st State
	old := `{"id":"x","magnet":"magnet:?xt=urn:btih:` + strings.Repeat("ab", 20) + `&tr=https%3A%2F%2Ft.example%2FPASSKEY%2Fannounce"}`
	if err := json.Unmarshal([]byte(old), &st); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(st.Magnet), "PASSKEY") || !st.HasPlainMagnet() {
		t.Fatalf("magnet %q plain %v", st.Magnet, st.HasPlainMagnet())
	}
}

func TestNotATorrentFileIsRefused(t *testing.T) {
	t.Parallel()
	notInfo, _ := bencode.Marshal(map[string]string{"hello": "world"})
	for _, b := range [][]byte{[]byte("<html>login first</html>"), notInfo} {
		if _, _, err := ParseFile(b); err == nil {
			t.Fatalf("%q was taken as a torrent file", b)
		}
	}
}
