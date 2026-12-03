package torrent

import (
	"testing"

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
