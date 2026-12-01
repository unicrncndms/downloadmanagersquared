package torrent

import (
	"bytes"
	"context"
	"crypto/sha1"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"
)

// Two lines completing a file's last pieces at once, while each still writes
// a chunk it fetched: the file is promoted from .part, whole, and no line's
// MarkComplete fails
// (.scratch/test-speed/issues/07).
func TestTwoLinesCompletingAtOnceLeaveTheFilePromoted(t *testing.T) {
	t.Parallel()
	const pieceLen = 16 << 10
	data := make([]byte, 4*pieceLen)
	for i := range data {
		data[i] = byte(i * 7)
	}
	info := metainfo.Info{Name: "file.bin", PieceLength: pieceLen, Length: int64(len(data))}
	for i := 0; i < len(data); i += pieceLen {
		h := sha1.Sum(data[i : i+pieceLen])
		info.Pieces = append(info.Pieces, h[:]...)
	}
	for round := range 50 {
		dir := t.TempDir()
		stor := storage.NewFileOpts(storage.NewFileClientOpts{
			ClientBaseDir: dir, PieceCompletion: storage.NewMapPieceCompletion(), Logger: slog.New(slog.DiscardHandler),
		})
		shared := &sharedStorage{ClientImpl: stor}
		var lines [2]storage.TorrentImpl
		for i := range lines {
			impl, err := shared.OpenTorrent(context.Background(), &info, metainfo.Hash{1})
			if err != nil {
				t.Fatal(err)
			}
			lines[i] = impl
		}
		// Each line fetched half the pieces; both mark theirs complete at once.
		var wg sync.WaitGroup
		errs := make([]error, info.NumPieces())
		for i := range info.NumPieces() {
			p := lines[i%2].Piece(info.Piece(i))
			if _, err := p.WriteAt(data[i*pieceLen:(i+1)*pieceLen], 0); err != nil {
				t.Fatal(err)
			}
		}
		// Meanwhile the other line still writes a chunk it fetched of each piece
		// (lines fetch pieces of their own, but the end of a download overlaps).
		stop := make(chan struct{})
		var writers sync.WaitGroup
		for i := range info.NumPieces() {
			writers.Go(func() {
				p := lines[(i+1)%2].Piece(info.Piece(i))
				for {
					select {
					case <-stop:
						return
					default:
					}
					p.WriteAt(data[i*pieceLen:i*pieceLen+1024], 0)
				}
			})
		}
		for i := range info.NumPieces() {
			wg.Go(func() { errs[i] = lines[i%2].Piece(info.Piece(i)).MarkComplete() })
		}
		wg.Wait()
		close(stop)
		writers.Wait()
		for i, err := range errs {
			if err != nil {
				t.Fatalf("round %d: piece %d: %v", round, i, err)
			}
		}
		got, err := os.ReadFile(filepath.Join(dir, "file.bin"))
		if err != nil || !bytes.Equal(got, data) {
			t.Fatalf("round %d: the file: %d bytes, %v", round, len(got), err)
		}
		if _, err := os.Stat(filepath.Join(dir, "file.bin.part")); err == nil {
			t.Fatalf("round %d: a .part is left beside the file", round)
		}
		for _, l := range lines {
			l.Close()
		}
		stor.Close()
	}
}

// A finished file deleted while seeding: the storage finds its pieces incomplete
// by itself, and a write to fetch them again reaches the disk, not dropped as
// a duplicate of a complete piece.
func TestAPieceFoundIncompleteTakesWritesAgain(t *testing.T) {
	t.Parallel()
	const pieceLen = 16 << 10
	data := bytes.Repeat([]byte{7}, pieceLen)
	h := sha1.Sum(data)
	info := metainfo.Info{Name: "file.bin", PieceLength: pieceLen, Length: pieceLen, Pieces: h[:]}
	dir := t.TempDir()
	stor := storage.NewFileOpts(storage.NewFileClientOpts{
		ClientBaseDir: dir, PieceCompletion: storage.NewMapPieceCompletion(), Logger: slog.New(slog.DiscardHandler),
	})
	defer stor.Close()
	impl, err := (&sharedStorage{ClientImpl: stor}).OpenTorrent(context.Background(), &info, metainfo.Hash{2})
	if err != nil {
		t.Fatal(err)
	}
	defer impl.Close()
	p := impl.Piece(info.Piece(0))
	p.WriteAt(data, 0)
	if err := p.MarkComplete(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "file.bin")); err != nil {
		t.Fatal(err)
	}
	if c := p.Completion(); c.Complete {
		t.Fatalf("the storage still says complete: %+v", c)
	}
	p.WriteAt(data, 0)
	if _, err := os.Stat(filepath.Join(dir, "file.bin.part")); err != nil {
		t.Fatalf("the write was dropped: %v", err)
	}
}
