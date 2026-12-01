package torrent

import (
	"testing"

	"github.com/anacrolix/generics"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"
)

// A big torrent fetched rarest-first can have pieces kept without piece 0: its
// record still counts, so a restart doesn't hash all of it again.
func TestAKeptRecordWithoutPieceZeroCounts(t *testing.T) {
	t.Parallel()
	pc := storage.NewMapPieceCompletion()
	ih := metainfo.Hash{1}
	if keptAny(pc, ih, 100) {
		t.Fatal("nothing kept, but a record was found")
	}
	if err := pc.Set(metainfo.PieceKey{InfoHash: ih, Index: 57}, generics.Some(true)); err != nil {
		t.Fatal(err)
	}
	if !keptAny(pc, ih, 100) {
		t.Fatal("piece 57 is kept, but the torrent was taken as having no record")
	}
	if keptAny(pc, metainfo.Hash{2}, 100) {
		t.Fatal("another torrent's record counted")
	}
}
