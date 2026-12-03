package torrent

import (
	"os"
	"testing"

	"github.com/anacrolix/torrent/storage"

	"downloadmanagersquared/engine/internal/download"
)

func rvSession(t *testing.T, cfg Config) *Session {
	t.Helper()
	s, err := NewSession(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

func rvBolt(t *testing.T) storage.PieceCompletion {
	t.Helper()
	pc, err := storage.NewBoltPieceCompletion(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	return pc
}

func rvRead(p string) []byte {
	b, _ := os.ReadFile(p)
	return b
}

// rvComplete is how many of the torrent's pieces the swarm client counts as
// complete, once a line carries it; -1 before. It reads the client rather than
// Summary, whose Done is cached from a poll.
func rvComplete(tor *Torrent) int {
	at := tor.main()
	if at == nil || at.Info() == nil {
		return -1
	}
	n := 0
	for i := range at.NumPieces() {
		if at.Piece(i).State().Complete {
			n++
		}
	}
	return n
}

func rvForever() float64 { return 100 } // seed ratio: keeps the torrent in the swarm once downloaded

func TestReview32MagnetWithoutHashRefused(t *testing.T) {
	s := rvSession(t, Config{})
	tor, err := s.Add(State{ID: "bad", Magnet: download.Secret("magnet:?dn=x"), Dir: t.TempDir()})
	if err == nil {
		t.Fatalf("Add accepted a magnet with no info hash (hash %q)", tor.InfoHash())
	}
}
