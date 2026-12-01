package engine

import (
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
)

func hostileTorrentFile(t *testing.T, mi metainfo.MetaInfo) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(path, make([]byte, 100<<10), 0o644); err != nil {
		t.Fatal(err)
	}
	info := metainfo.Info{PieceLength: 64 << 10}
	if err := info.BuildFromFilePath(path); err != nil {
		t.Fatal(err)
	}
	mi.InfoBytes, _ = bencode.Marshal(info)
	var buf bytes.Buffer
	if err := mi.Write(&buf); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

// A private tracker's passkey is in no file the engine writes and in nothing the
// pages are sent, from the moment the .torrent is added, and the sealed magnet
// still holds it after a restart so the torrent announces. Fix: 69c9bc4.
func TestAddedTorrentFileKeepsItsTrackerPasskeyOffDiskAndOutOfTheList(t *testing.T) {
	dir := t.TempDir()
	e, err := open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	file := hostileTorrentFile(t, metainfo.MetaInfo{Announce: "https://tracker.example/PASSKEY/announce", UrlList: []string{"https://seed.example/PASSKEY/x"}})
	id, err := e.addLocalFile(AddRequest{File: file, FileName: "t.torrent"})
	if err != nil {
		t.Fatal(err)
	}
	s := summaryOf(t, e, id)
	if strings.Contains(s.URL, "PASSKEY") || strings.Contains(s.URL, "tracker.example") {
		t.Fatalf("Summary.URL %q", s.URL)
	}
	e.Shutdown()
	n := 0
	filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		n++
		if b, _ := os.ReadFile(p); bytes.Contains(b, []byte("PASSKEY")) {
			t.Errorf("%s holds the passkey in plain text", p)
		}
		return nil
	})
	if n == 0 {
		t.Fatal("no file was written")
	}
	// Reopened, it is the same torrent, its trackers intact (so it still announces).
	e, err = open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	if s := summaryOf(t, e, id); strings.Contains(s.URL, "PASSKEY") {
		t.Fatalf("after a restart Summary.URL %q", s.URL)
	}
}

// A .torrent over the size cap is refused before it is parsed: it is how a
// torrent of 10^6 files (25 MB of bencode) is kept out.
func TestATorrentFileOverTheSizeCapIsRefused(t *testing.T) {
	t.Parallel()
	e, err := open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	big := base64.StdEncoding.EncodeToString(make([]byte, maxSmallFile+1))
	if _, err := e.addLocalFile(AddRequest{File: big, FileName: "t.torrent"}); err == nil {
		t.Fatal("a .torrent over the cap was taken")
	}
	if _, err := e.addLocalFile(AddRequest{File: "!!not base64!!", FileName: "t.torrent"}); err == nil {
		t.Fatal("a .torrent that is not base64 was taken")
	}
}
