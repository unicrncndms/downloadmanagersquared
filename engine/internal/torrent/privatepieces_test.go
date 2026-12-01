package torrent

import (
	"testing"

	"github.com/anacrolix/torrent/storage"

	"downloadmanagersquared/engine/internal/download"
)

// A private window's torrent keeps which pieces it has in memory, not in the
// session's piece record on disk: nothing of it is left after a restart.
func TestAPrivateTorrentsPiecesStayOutOfTheRecord(t *testing.T) {
	t.Parallel()
	kept := storage.NewMapPieceCompletion() // stands in for the data folder's bolt file
	s, err := NewSession(Config{Completion: kept})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	m := download.Secret("magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567")
	for _, private := range []bool{false, true} {
		tor, err := s.Add(State{Magnet: m, Private: private})
		if err != nil {
			t.Fatal(err)
		}
		_, shared := tor.completion().(keptCompletion)
		if shared == private {
			t.Errorf("private %v: uses the session's piece record: %v", private, shared)
		}
	}
}
