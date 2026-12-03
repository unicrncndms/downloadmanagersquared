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
	"downloadmanagersquared/engine/internal/paths"
	"downloadmanagersquared/engine/internal/torrent"
)

// Ticket 11: a null interface record in settings.json must not stop the engine from starting.
func TestReview11NullInterfaceStartup(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"interfaces":{"Ethernet":null}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("open panicked on a null interface record: %v", r)
		}
	}()
	e, err := open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	e.Shutdown()
}

// Ticket 20: Finished for a group member after every member left the queue must not panic.
func TestReview20RemovedGroupFinish(t *testing.T) {
	e, err := open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	e.settings.MaxParallel = 0
	b := []byte(`<metalink xmlns="urn:ietf:params:xml:ns:metalink">
  <file name="a.iso"><url>https://a.example/a.iso</url></file>
  <file name="b.iso"><url>https://a.example/b.iso</url></file>
</metalink>`)
	id, err := e.addMetalink(b, AddRequest{URL: "https://site.example/x.meta4"}, paths.Off)
	if err != nil {
		t.Fatal(err)
	}
	d, err := e.get(id)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, j := range e.queue.List() {
		ids = append(ids, j.Summary().ID)
	}
	e.RemoveMany(ids, false)
	if n := len(e.queue.List()); n != 0 {
		t.Fatalf("%d left in the queue", n)
	}
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("Finished panicked with an empty group: %v", r)
		}
	}()
	e.Finished(d)
}

// Ticket 63: a Replace answer authorizes replacing the file the question showed, not one in a folder chosen since.
func TestReview63ReplaceStaysWithShownFolder(t *testing.T) {
	e, err := open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	e.settings.MaxParallel = 0
	e.settings.OnExists = OnExistsAsk
	shown, other := t.TempDir(), t.TempDir()
	for _, d := range []string{shown, other} {
		os.WriteFile(filepath.Join(d, "a.iso"), []byte("old"), 0o600)
	}
	e.settings.SaveDir = shown
	r, err := e.addAsking(AddRequest{URL: "https://example.com/a.iso"})
	if err != nil {
		t.Fatal(err)
	}
	ask := r.(map[string]string)["ask"]
	if ask == "" {
		t.Fatalf("not held: %v", r)
	}
	e.mu.Lock()
	e.settings.SaveDir = other
	e.mu.Unlock()
	res, err := e.answerAsk(ask, "replace")
	if err != nil {
		return // refused: fine
	}
	if m, _ := res.(map[string]string); m["ask"] != "" {
		return // asked again: fine
	}
	for _, j := range e.queue.List() {
		if d, ok := j.(*download.Download); ok && d.Summary().Dir == other && d.State().Replace != "" {
			t.Fatalf("replace authorized for %s, but the question showed %s", d.State().Replace, filepath.Join(shown, "a.iso"))
		}
	}
}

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
