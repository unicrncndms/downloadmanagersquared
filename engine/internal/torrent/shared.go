package torrent

import (
	"context"
	"io"
	"os"
	"sort"
	"sync"
	"sync/atomic"

	g "github.com/anacrolix/generics"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"
)

// sharedStorage gives every line's client of one torrent the same TorrentImpl,
// so there is one set of file handles and one piece completion however many
// clients write. Two TorrentImpls over the same files break on Windows: the one
// finishing the file renames its .part while the other holds it open. The
// TorrentImpl closes when the last client has closed its torrent.
//
// Each client still marks pieces complete on its own goroutine, and the one
// completing a file renames its .part: its pieces are locked (lockedPiece) so
// no other line writes or promotes through the file meanwhile.
type sharedStorage struct {
	storage.ClientImpl
	mu   sync.Mutex
	open map[metainfo.Hash]*sharedTorrent
	read func(piece int) // tests: called as a piece is read whole, for its hash
	hook func()          // tests: called as a torrent's storage opens, under mu
	// root is the torrent's name on disk, set by claim before the storage opens.
	// The file storage asks for paths under mu: it must not wait for the
	// torrent's lock, which a pause holds while it waits for mu (settle).
	root string
	// protect are the pieces of files not the torrent's, or that it adopts
	// (ExistsCheck): never written, and a failed hash only marks them
	// incomplete, through pc, where the storage would rename the file to its
	// .part and write into it. foreign are those of files not the torrent's: a
	// passed hash only marks them complete, where the storage would promote
	// such a file's .part. An adopted file has no .part, so a passed piece of
	// it goes through the storage, which promotes the torrent's .part beside it.
	protect, foreign []bool
	// wrote are the files the storage wrote into since it opened: the
	// torrent's from then on (Torrent.recordWrittenLocked).
	wrote *writes
	pc    storage.PieceCompletion
}

// writes are the files the storage wrote a byte of. By byte, not by piece: a
// block written into one file of a piece two files share leaves the other as it was.
type writes struct {
	pieceLen int64
	ends     []int64 // each file's end in the torrent's data, in the torrent's order
	file     []atomic.Bool
	paths    []string // each file's path ("" for none), for markCreated
}

func newWrites(info *metainfo.Info, paths []string) *writes {
	w := &writes{pieceLen: info.PieceLength, paths: paths}
	for _, f := range info.UpvertedFiles() {
		w.ends = append(w.ends, f.TorrentOffset+f.Length)
	}
	w.file = make([]atomic.Bool, len(w.ends))
	return w
}

// mark notes the files that n bytes at off into piece hold.
func (w *writes) mark(piece int, off int64, n int) {
	if w == nil || n <= 0 {
		return
	}
	start := int64(piece)*w.pieceLen + off
	end := start + int64(n)
	for i := sort.Search(len(w.ends), func(i int) bool { return w.ends[i] > start }); i < len(w.ends); i++ {
		if i > 0 && w.ends[i-1] >= end { // the file starts past the bytes
			break
		}
		w.file[i].Store(true)
	}
}

// markCreated notes the file at off into piece if a write that failed there
// left its .part as a regular file: the storage creates it before writing.
func (w *writes) markCreated(piece int, off int64) {
	if w == nil {
		return
	}
	at := int64(piece)*w.pieceLen + off
	i := sort.Search(len(w.ends), func(i int) bool { return w.ends[i] > at })
	if i >= len(w.ends) || i >= len(w.paths) || w.paths[i] == "" {
		return
	}
	// Only a file: a folder (or link) there is not one the storage created.
	if fi, err := os.Lstat(w.paths[i] + ".part"); err == nil && fi.Mode().IsRegular() {
		w.file[i].Store(true)
	}
}

type sharedTorrent struct {
	impl  storage.TorrentImpl
	refs  int
	mu    sync.RWMutex // the pieces': writes share it, marking complete or not holds it alone
	done  sync.Map     // piece index: marked complete through it, and not found incomplete since
	read  func(piece int)
	ih    metainfo.Hash
	pc    storage.PieceCompletion
	prot  []bool
	frgn  []bool
	wrote *writes
}

func (s *sharedStorage) OpenTorrent(ctx context.Context, info *metainfo.Info, ih metainfo.Hash) (storage.TorrentImpl, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.open == nil {
		s.open = map[metainfo.Hash]*sharedTorrent{}
	}
	st := s.open[ih]
	if st == nil {
		if s.hook != nil {
			s.hook()
		}
		impl, err := s.ClientImpl.OpenTorrent(ctx, info, ih)
		if err != nil {
			return impl, err
		}
		st = &sharedTorrent{impl: impl, read: s.read, ih: ih, pc: s.pc, prot: s.protect, frgn: s.foreign, wrote: s.wrote}
		if piece := impl.Piece; piece != nil {
			st.impl.Piece = func(p metainfo.Piece) storage.PieceImpl { return st.lock(piece(p), p) }
		}
		if piece := impl.PieceWithHash; piece != nil {
			st.impl.PieceWithHash = func(p metainfo.Piece, h g.Option[[]byte]) storage.PieceImpl {
				return st.lock(piece(p, h), p)
			}
		}
		s.open[ih] = st
	}
	st.refs++
	out := st.impl
	var once sync.Once
	out.Close = func() (err error) {
		once.Do(func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			if st.refs--; st.refs > 0 {
				return
			}
			if s.open[ih] == st {
				delete(s.open, ih)
			}
			st.mu.Lock() // a piece being marked complete renames its .part: closing would cut that short
			err = st.impl.Close()
			st.mu.Unlock()
		})
		return err
	}
	return out, nil
}

// settle waits until no piece of a torrent open in s is being marked complete.
// The library marks a piece complete without its own lock, after the piece
// counts as complete: a torrent dropped as it completed closed its storage
// while the last piece's .part was being renamed, and the file stayed a .part
// (.scratch/test-speed/issues/09).
func (s *sharedStorage) settle() {
	s.mu.Lock()
	open := make([]*sharedTorrent, 0, len(s.open))
	for _, st := range s.open {
		open = append(open, st)
	}
	s.mu.Unlock()
	for _, st := range open {
		st.mu.Lock()
		st.mu.Unlock() //lint:ignore SA2001 waiting for the holders is the point
	}
}

func (st *sharedTorrent) protected(i int) bool { return i < len(st.prot) && st.prot[i] }

func (st *sharedTorrent) lock(p storage.PieceImpl, mp metainfo.Piece) storage.PieceImpl {
	return lockedPiece{p, st, mp.Index(), mp.Length()}
}

// lockedPiece is a piece of a torrent the lines share. Two lines completing a
// file's last pieces at once raced its .part: one renamed it while the other
// flushed or wrote through it, and the file stayed unpromoted
// (.scratch/test-speed/issues/07). A chunk the other line writes into a piece
// already complete is dropped: it is the same bytes, and written it would make
// the .part again beside the finished file.
type lockedPiece struct {
	p      storage.PieceImpl
	st     *sharedTorrent
	index  int
	length int64
}

func (l lockedPiece) ReadAt(b []byte, off int64) (int, error) {
	l.st.mu.RLock()
	defer l.st.mu.RUnlock()
	return l.p.ReadAt(b, off)
}

func (l lockedPiece) WriteAt(b []byte, off int64) (int, error) {
	l.st.mu.RLock()
	defer l.st.mu.RUnlock()
	if _, ok := l.st.done.Load(l.index); ok || l.st.protected(l.index) {
		return len(b), nil
	}
	n, err := l.p.WriteAt(b, off)
	// Only the files the storage reached: a write that stopped short claims none past it.
	l.st.wrote.mark(l.index, off, n)
	if err != nil {
		l.st.wrote.markCreated(l.index, off+int64(n))
	}
	return n, err
}

func (l lockedPiece) MarkComplete() error {
	l.st.mu.Lock()
	defer l.st.mu.Unlock()
	var err error
	if l.index < len(l.st.frgn) && l.st.frgn[l.index] { // the storage would promote a .part that is not the torrent's
		err = l.st.pc.Set(metainfo.PieceKey{InfoHash: l.st.ih, Index: l.index}, g.Some(true))
	} else {
		err = l.p.MarkComplete()
	}
	if err == nil {
		l.st.done.Store(l.index, true)
	}
	return err
}

func (l lockedPiece) MarkNotComplete() error {
	l.st.mu.Lock()
	defer l.st.mu.Unlock()
	l.st.done.Delete(l.index)
	if l.st.protected(l.index) {
		return l.st.pc.Set(metainfo.PieceKey{InfoHash: l.st.ih, Index: l.index}, g.Some(false))
	}
	return l.p.MarkNotComplete()
}

// Completion also forgets a piece the storage now finds incomplete (its file
// was deleted, say): the storage marks that itself, not through MarkNotComplete,
// and the piece's writes must go through again.
func (l lockedPiece) Completion() storage.Completion {
	l.st.mu.RLock()
	defer l.st.mu.RUnlock()
	c := l.p.Completion()
	if c.Ok && !c.Complete {
		l.st.done.Delete(l.index)
	}
	return c
}

// WriteTo keeps the file storage's own (hashing reads the piece through it).
func (l lockedPiece) WriteTo(w io.Writer) (int64, error) {
	if l.st.read != nil {
		l.st.read(l.index)
	}
	l.st.mu.RLock()
	defer l.st.mu.RUnlock()
	if wt, ok := l.p.(io.WriterTo); ok {
		return wt.WriteTo(w)
	}
	return io.Copy(w, io.NewSectionReader(l.p, 0, l.length))
}
