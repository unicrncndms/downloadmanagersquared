package engine

import (
	"crypto/rand"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"

	"downloadmanagersquared/engine/internal/atomicfile"
	"downloadmanagersquared/engine/internal/download"
	"downloadmanagersquared/engine/internal/torrent"
)

// Ticket 33: deleteFile on a multi-file torrent must not recycle the whole top-level folder.
func TestReview33TorrentDeleteFileKeepsOthersFiles(t *testing.T) {
	var recycled []string
	old := recycleFile
	recycleFile = func(p string) error { recycled = append(recycled, p); return nil }
	t.Cleanup(func() { recycleFile = old })
	dir, saveDir := t.TempDir(), t.TempDir()
	top := filepath.Join(saveDir, "pack")
	os.MkdirAll(top, 0o755)
	for _, n := range []string{"a.bin", "b.bin"} {
		data := make([]byte, 100<<10)
		rand.Read(data)
		os.WriteFile(filepath.Join(top, n), data, 0o644)
	}
	info := metainfo.Info{PieceLength: 64 << 10}
	if err := info.BuildFromFilePath(top); err != nil {
		t.Fatal(err)
	}
	ib, err := bencode.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	mi := metainfo.MetaInfo{InfoBytes: ib}
	m := metainfo.Magnet{InfoHash: mi.HashInfoBytes(), DisplayName: info.Name}
	os.WriteFile(filepath.Join(top, "mine.txt"), []byte("not part of the torrent"), 0o644) // added after the torrent was built
	st := torrent.State{
		ID: "t33", Magnet: download.Secret(m.String()), Info: ib, Dir: saveDir, Name: info.Name, Size: info.TotalLength(),
		Status: download.StatusCompleted, Added: time.Now(), Finished: time.Now(),
	}
	if err := atomicfile.WriteJSON(filepath.Join(dir, "torrents", st.ID+".json"), st); err != nil {
		t.Fatal(err)
	}
	e, err := open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	raw, _ := json.Marshal(idParams{ID: "t33"})
	if _, err := e.Call(nil, "deleteFile", raw); err != nil {
		t.Fatal(err)
	}
	for _, p := range recycled {
		if p == top {
			t.Fatalf("recycled the whole torrent folder %s, which holds mine.txt", p)
		}
	}
	if len(recycled) == 0 {
		t.Fatal("recycled nothing")
	}
}
