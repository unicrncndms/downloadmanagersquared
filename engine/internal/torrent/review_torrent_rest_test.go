package torrent

import (
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anacrolix/generics"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"

	"downloadmanagersquared/engine/internal/download"
)

// A legacy v2-only torrent's kept completion is found under the cut-short v2 key.
func TestLegacyV2OnlyTorrentFindsItsKeptCompletion(t *testing.T) {
	pc := storage.NewMapPieceCompletion()
	s, err := NewSession(Config{Completion: pc})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	h := "1220" + "11111111111111111111111111111111111111111111111111111111111111aa"
	tor, err := s.Add(State{ID: "a", Magnet: download.Secret("magnet:?xt=urn:btmh:" + h), Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	pc.Set(metainfo.PieceKey{InfoHash: tor.key, Index: 0}, generics.Some(true))
	tor.mu.Lock()
	defer tor.mu.Unlock()
	if !tor.ranLocked(&metainfo.Info{PieceLength: 1 << 14, Length: 1 << 15, Pieces: make([]byte, 40)}) {
		t.Fatal("a v2-only torrent with kept completion is not seen as having run")
	}
}

// Web seeds follow the main line: when the lines swap order, the old main line lets go of them.
func TestWebSeedsMoveWithTheMainLine(t *testing.T) {
	sw := newSwarm(t, 1, 2<<20)
	var n1, n2 atomic.Int32
	lines := []Iface{sw.iface("wlan", &n1), sw.iface("eth", &n2)}
	s, err := NewSession(Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.SetIfaces(lines)
	m := metainfo.Magnet{InfoHash: sw.hash, DisplayName: "file.bin", Params: map[string][]string{
		"ws": {"http://192.0.2.50/file.bin"},
	}}
	tor, err := s.Add(State{ID: "ws", Magnet: download.Secret(m.String()), Info: sw.infoBytes(t), Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	tor.Start()
	defer tor.Stop(download.StatusPaused)
	waitFor(t, "both lines to carry the torrent", 20*time.Second, func() bool { return len(tor.lineTors()) == 2 })
	s.SetIfaces([]Iface{lines[1], lines[0]}) // eth is main now
	waitFor(t, "the web seeds to be on eth only", 10*time.Second, func() bool {
		for _, lt := range tor.lineTors() {
			if lt.web.Load() != (lt.is.ID == "eth") {
				return false
			}
		}
		return true
	})
}

// A restored completed row whose choice was only empty files still shows size 0.
func TestRestoredEmptySelectionKeepsZeroSize(t *testing.T) {
	src := t.TempDir()
	os.Mkdir(filepath.Join(src, "pack"), 0o755)
	os.WriteFile(filepath.Join(src, "pack", "a_empty.bin"), nil, 0o644)
	os.WriteFile(filepath.Join(src, "pack", "b_full.bin"), make([]byte, 512<<10), 0o644)
	sw := newSwarmOf(t, 0, src, "pack", false)
	s, err := NewSession(Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var skip []int
	for i, f := range sw.info.UpvertedFiles() {
		if f.Length != 0 {
			skip = append(skip, i)
		}
	}
	tor, err := s.Add(State{ID: "e", Magnet: sw.magnet(), Info: sw.infoBytes(t), Dir: t.TempDir(),
		Skip: skip, Status: download.StatusCompleted, Finished: time.Now(), Size: 512 << 10})
	if err != nil {
		t.Fatal(err)
	}
	if sum := tor.Summary(); sum.Size != 0 || sum.Done != 0 {
		t.Fatalf("size %d done %d, want 0 and 0", sum.Size, sum.Done)
	}
}

// A hybrid torrent added by a v2-only magnet keeps its completion under the v1 hash from its info.
func TestLegacyHybridByV2MagnetFindsItsKeptCompletion(t *testing.T) {
	pc := storage.NewMapPieceCompletion()
	s, err := NewSession(Config{Completion: pc})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	info := []byte("d6:lengthi32768e4:name1:a12:piece lengthi16384e6:pieces40:" + string(make([]byte, 40)) + "e")
	h := "1220" + "11111111111111111111111111111111111111111111111111111111111111aa"
	tor, err := s.Add(State{ID: "a", Magnet: download.Secret("magnet:?xt=urn:btmh:" + h), Info: info, Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	pc.Set(metainfo.PieceKey{InfoHash: metainfo.HashBytes(info), Index: 0}, generics.Some(true))
	tor.mu.Lock()
	defer tor.mu.Unlock()
	if !tor.ranLocked(&metainfo.Info{PieceLength: 1 << 14, Length: 1 << 15, Pieces: make([]byte, 40)}) {
		t.Fatal("a hybrid torrent with kept completion is not seen as having run")
	}
}

// A restored completed torrent of only empty files, all selected, keeps size 0.
func TestRestoredAllEmptyTorrentKeepsZeroSize(t *testing.T) {
	src := t.TempDir()
	os.Mkdir(filepath.Join(src, "pack"), 0o755)
	os.WriteFile(filepath.Join(src, "pack", "a_empty.bin"), nil, 0o644)
	sw := newSwarmOf(t, 0, src, "pack", false)
	s, err := NewSession(Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	tor, err := s.Add(State{ID: "e", Magnet: sw.magnet(), Info: sw.infoBytes(t), Dir: t.TempDir(),
		Status: download.StatusCompleted, Finished: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if sum := tor.Summary(); sum.Size != 0 || sum.Done != 0 {
		t.Fatalf("size %d done %d, want 0 and 0", sum.Size, sum.Done)
	}
}
