package archive

import (
	"bufio"
	"cmp"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/klauspost/compress/flate"
	"github.com/klauspost/compress/zstd"

	"downloadmanagersquared/engine/internal/archive/deflate64"
	"downloadmanagersquared/engine/internal/guard"
	"downloadmanagersquared/engine/internal/winutil"
)

// Range is the bytes [Start, End) of the archive file.
type Range struct{ Start, End int64 }

// PartSuffix marks a file still being extracted.
const PartSuffix = ".dms.part"

// freeReach is how far freeing an Entry may reach into a done neighbour's
// bytes, so the allocation unit they share is freed too (NTFS frees whole
// units: 64 KB, more on disks with large clusters).
const freeReach = 1 << 20

// Extractor extracts an archive's Entries out of the file it is downloading
// into, each as soon as all its bytes are there, and frees their bytes in
// that file once they are. The file must be sparse (winutil.SetSparse).
//
// The output folder stands for the archive's Root when it has one: an Entry
// "Game/bin/x.exe" of an archive with Root "Game" goes to <dir>/bin/x.exe, so
// the caller names dir after Root (numbered if taken) and it isn't nested
// twice. Without a Root, Entries go under dir as they are.
//
// An Extractor is not safe for use by several goroutines at once.
type Extractor struct {
	a         *Archive
	f         File
	dir       string
	out       *os.Root // valid while an output operation holds a reference
	outMu     sync.Mutex
	wroteMu   sync.Mutex
	wrote     []string // published files and made folders since the last Extract returned, relative to dir
	outRefs   int
	outID     os.FileInfo // original folder, including while its handle is closed
	rel       []string    // per Entry: its path under dir, '/'-separated; "" is dir itself
	done      []bool
	files     int          // Entries that are files
	extracted atomic.Int64 // of those, done; read by Progress from other goroutines
	pending   atomic.Int64 // of those, written by the Extract call under way but not done until it settles
	first     int          // Entries before this are all done
	unordered int          // top: 0 not checked, 1 Entries in order of their bytes, 2 not

	folders map[string]int // folded folder Entry path -> its index

	s *stream // the large Entry being extracted as its bytes arrive, if any

	z *blockExtract // a 7z's or a RAR's

	fl flusher // the files written, being flushed to disk

	// Mark, if set, is called on each file before it takes its final name.
	// It may be called from several goroutines at once.
	Mark func(file *os.File)

	// Keep, while set, frees nothing: an Entry is done once extracted and its
	// files flushed, and a large one's bytes stay behind its decompressor. The
	// archive stays whole on disk, so a stop decodes it again from bytes still
	// there (archive keeping, ADR 0007). It may change between calls.
	Keep bool

	// Freeing, if set, is called with the bytes about to be freed, before
	// they are, from the goroutine calling Extract. It must have them
	// recorded as freed and saved when it returns: bytes freed but not saved
	// would be taken as on disk after a crash. An error stops the free.
	Freeing func([]Range) error
}

// Result is what one call to Extract did, for the caller to save.
type Result struct {
	Done   []Entry // extracted, checked and renamed into place
	Freed  []Range // their bytes, now freed in the archive file
	Failed []*Failure
	Wrote  []string // what it published or made under the output folder, '/'-separated: all it put there

	// More: a large Entry stopped after freeing a step of its bytes, with
	// more of them on disk. Save the above, then call again without waiting.
	More bool
}

// Failure is an Entry whose bytes are wrong: its CRC32 or size doesn't match
// the central directory, or its data can't be read. Nothing of it is kept and
// its bytes aren't freed. The Extractor doesn't try it again on its own: it is
// extracted again the next time Extract is called while its whole Range is
// on disk, so the caller fetches that Range again first.
type Failure struct {
	Entry  Entry
	Range  Range
	Reason string
}

func (f *Failure) Error() string { return fmt.Sprintf("%s: %s", f.Entry.Name, f.Reason) }

// NewExtractor extracts a's Entries from f into dir. done lists the Start of
// every Entry already extracted before: those are never checked or written
// again, whatever has happened to their files since.
func NewExtractor(a *Archive, f *os.File, dir string, done []int64) (*Extractor, error) {
	return NewExtractorFrom(a, Sparse(f), dir, done)
}

// File is what an Extractor reads an archive from and frees its bytes in: a
// download's sparse .part (Sparse), or a split archive's parts end to end.
type File interface {
	io.ReaderAt
	Size() (int64, error)
	Free(off, n int64) error // frees whole allocation units within [off, off+n)
}

// Sparse is a sparse file as a File.
func Sparse(f *os.File) File { return sparseFile{f} }

type sparseFile struct{ *os.File }

func (s sparseFile) Size() (int64, error) {
	fi, err := s.Stat()
	if err != nil {
		return 0, err
	}
	return fi.Size(), nil
}

func (s sparseFile) Free(off, n int64) error { return winutil.FreeRange(s.File, off, n) }

// NewExtractorFrom is NewExtractor for any File.
func NewExtractorFrom(a *Archive, f File, dir string, done []int64) (*Extractor, error) {
	x := &Extractor{a: a, f: f, dir: dir, done: make([]bool, len(a.Entries)), folders: map[string]int{}}
	x.fl.init()
	var err error
	if a.z != nil {
		x, err = newSevenExtractor(x, done)
	} else if a.rar {
		x, err = newRarExtractor(x, done)
	} else {
		err = x.initZip(done)
	}
	if err != nil {
		return nil, err
	}
	if err := x.holdOutput(); err != nil {
		return nil, err
	}
	defer x.releaseOutput()
	// A large ZIP Entry left unfinished starts over.
	if a.z == nil && !a.rar {
		for i, e := range a.Entries {
			if !e.Dir && !x.done[i] && large(e) {
				path := tempPath(x.path(i))
				if err = x.checkOutput(path); err == nil {
					err = x.removeTemp(path)
				}
				if err != nil {
					return nil, err
				}
			}
		}
	}
	return x, nil
}

func (x *Extractor) initZip(done []int64) error {
	a := x.a
	was := map[int64]bool{}
	for _, s := range done {
		was[s] = true
	}
	names := map[string]bool{}
	for i, e := range a.Entries {
		rel := strings.TrimSuffix(e.Name, "/")
		if a.Root != "" {
			// Every Entry's first element is the Root, maybe in other case.
			_, rel, _ = strings.Cut(rel, "/")
		}
		x.rel = append(x.rel, rel)
		// Its folders too, as they'd be made for it.
		for p := strings.ToLower(rel); p != ""; p = parent(p) {
			names[p] = true
		}
		x.done[i] = was[e.Start]
		if e.Dir {
			x.folders[strings.ToLower(rel)] = i
			continue
		}
		x.files++
		if x.done[i] {
			x.extracted.Add(1)
		}
	}
	for i, e := range a.Entries {
		if e.Dir {
			continue
		}
		tmp := filepath.ToSlash(tempPath(filepath.FromSlash(x.rel[i])))
		if names[strings.ToLower(tmp)] {
			return unsupported("A file in it is named like the files DMS² hasn't finished extracting (%s)", tmp)
		}
	}
	x.skipDone()
	return nil
}

// parent is the folder p is in, "" for the top.
func parent(p string) string {
	if j := strings.LastIndexByte(p, '/'); j >= 0 {
		return p[:j]
	}
	return ""
}

// skipDone moves first past the Entries done.
func (x *Extractor) skipDone() {
	for x.first < len(x.done) && x.done[x.first] {
		x.first++
	}
}

// Progress is how many of the archive's files are extracted.
// A RAR's files are only known as they come: of is 0 until it is finished.
// For a zip or a 7z (of known from the start) it may be called while Extract
// runs on another goroutine, and counts the files that call has written so far:
// a whole archive on disk is extracted in one call.
func (x *Extractor) Progress() (files, of int) {
	if x.z != nil && x.z.rar != nil {
		n := int(x.z.rar.files.Load())
		if x.Finished() {
			return n, n
		}
		return n, 0
	}
	return min(int(x.extracted.Load()+x.pending.Load()), x.files), x.files
}

// top is where Extract may stop looking: the first byte past all that is on
// disk. It is MaxInt64 when the Entries are not in the order of their bytes,
// or the size isn't known, so that nothing is skipped wrongly.
func (x *Extractor) top(missing []Range) int64 {
	if x.unordered == 0 {
		x.unordered = 1
		for i := 1; i < len(x.a.Entries); i++ {
			if x.a.Entries[i].Start < x.a.Entries[i-1].Start {
				x.unordered = 2
				break
			}
		}
	}
	size, err := x.f.Size()
	if x.unordered == 2 || err != nil || len(missing) == 0 {
		return math.MaxInt64
	}
	if d := x.a.DirStart; d > 0 && d < size {
		size = d // the central directory, fetched first, is no Entry's bytes
	}
	if last := missing[len(missing)-1]; last.End >= size {
		return last.Start
	}
	return size
}

// Finished: every Entry is done.
// Done says whether Entry i is extracted.
func (x *Extractor) Done(i int) bool { return x.done[i] }

func (x *Extractor) Finished() bool { return x.first == len(x.done) && (x.z == nil || x.z.prepared) }

// Extract extracts every Entry not done yet whose bytes are all on disk, in
// archive order. missing is what isn't on disk yet, as the download's plan
// has it. It stops at the first error that isn't the Entry's own fault (the
// disk, the output folder, ctx), returning what it did up to then.
func (x *Extractor) Extract(ctx context.Context, missing []Range) (r Result, err error) {
	defer func() { r.Wrote = x.takeWrote() }()
	if err := x.holdOutput(); err != nil {
		return r, err
	}
	defer x.releaseOutput()
	missing = merge(missing)
	if x.z != nil && x.z.rar != nil {
		return x.extractRar(ctx, missing)
	}
	if x.z != nil {
		return x.extract7z(ctx, missing)
	}
	touched := map[string]bool{} // folders written into
	defer x.restoreFolderTimes(touched)
	defer x.skipDone()
	var ready []int // extracted in this call: done once their files are flushed
	defer func() {
		if serr := x.settle(ready, &r); err == nil {
			err = serr
		}
	}()
	top := x.top(missing)
	for i := x.first; i < len(x.a.Entries); i++ {
		e := x.a.Entries[i]
		if e.Start >= top {
			break // nothing past the last byte on disk can be extracted yet
		}
		isLarge := !e.Dir && large(e)
		if x.done[i] || !isLarge && !x.ready(e, missing) {
			continue
		}
		if err := ctx.Err(); err != nil {
			return r, err
		}
		if e.Dir {
			if err := x.mkdir(x.path(i)); err != nil {
				return r, err
			}
			touched[x.rel[i]] = true
		} else {
			var bad string
			var err error
			finished := true
			if isLarge {
				bad, finished, err = x.streamStep(ctx, i, missing, &r)
			} else {
				bad, err = x.extractFile(ctx, i, e)
			}
			if err != nil {
				return r, err
			}
			if bad != "" {
				r.Failed = append(r.Failed, &Failure{Entry: e, Range: Range{e.Start, e.End}, Reason: bad})
				continue
			}
			if !finished {
				continue
			}
		}
		for p := x.rel[i]; p != ""; {
			p = parent(p)
			touched[p] = true
		}
		ready = append(ready, i)
		if !e.Dir {
			x.pending.Add(1)
		}
	}
	return r, nil
}

// settle makes the Entries in ready done once the files written for them are
// flushed to disk, and frees their bytes, all in one go so they are saved
// once. Done only once their bytes are freed: an Entry done is never looked at
// again, so its bytes would stay. If flushing or freeing fails, none of them
// is done, and they are extracted again next time.
func (x *Extractor) settle(ready []int, r *Result) error {
	defer x.pending.Store(0) // counted in extracted now, or extracted again next time
	if len(ready) == 0 {
		return nil
	}
	if err := x.fl.wait(ready...); err != nil {
		return err
	}
	for _, i := range ready {
		x.done[i] = true
	}
	rs := make([]Range, len(ready))
	for k, i := range ready {
		rs[k] = x.reach(i)
	}
	if err := x.freeAll(rs); err != nil {
		for _, i := range ready {
			x.done[i] = false
		}
		return err
	}
	freed := !x.Keep
	for _, i := range ready {
		e := x.a.Entries[i]
		switch {
		case x.z != nil && x.z.rar == nil:
			x.extracted.Add(int64(len(x.a.z.blocks[i]))) // a 7z block's files
		case x.z == nil && !e.Dir:
			x.extracted.Add(1)
		}
		r.Done = append(r.Done, e)
		if freed {
			r.Freed = append(r.Freed, Range{e.Start, e.End})
		}
	}
	return nil
}

// merge sorts ranges and joins those that overlap or touch, so ready can
// search them.
func merge(rs []Range) []Range {
	rs = slices.Clone(rs)
	slices.SortFunc(rs, func(a, b Range) int { return cmp.Compare(a.Start, b.Start) })
	out := rs[:0]
	for _, r := range rs {
		if r.End <= r.Start {
			continue
		}
		if n := len(out); n > 0 && r.Start <= out[n-1].End {
			out[n-1].End = max(out[n-1].End, r.End)
			continue
		}
		out = append(out, r)
	}
	return out
}

// ready: every byte of the Entry is on disk.
func (x *Extractor) ready(e Entry, missing []Range) bool { return onDisk(missing, e.Start, e.End) }

// onDisk: none of [start, end) is in missing, which merge has sorted.
func onDisk(missing []Range, start, end int64) bool { return onDiskTo(missing, start) >= end }

// onDiskTo is where the bytes on disk from at on end: the start of the first
// missing range at or after at, or at itself if it is missing.
func onDiskTo(missing []Range, at int64) int64 {
	i, _ := slices.BinarySearchFunc(missing, at, func(r Range, at int64) int { return cmp.Compare(r.End, at+1) })
	if i == len(missing) {
		return math.MaxInt64
	}
	return max(missing[i].Start, at)
}

func (x *Extractor) path(i int) string {
	return filepath.Clean(filepath.FromSlash(x.rel[i]))
}

// reach is the bytes freeing Entry i frees: its own, and up to freeReach into
// the done Entries around it, so that the allocation units they share go too.
func (x *Extractor) reach(i int) Range {
	es := x.a.Entries
	lo, hi := es[i].Start, es[i].End
	for j := i - 1; j >= 0 && x.done[j] && lo > es[i].Start-freeReach; j-- {
		lo = max(es[j].Start, es[i].Start-freeReach)
	}
	for j := i + 1; j < len(es) && x.done[j] && hi < es[i].End+freeReach; j++ {
		hi = min(es[j].End, es[i].End+freeReach)
	}
	return Range{lo, hi}
}

// freeAll frees rs in the archive file, once Freeing has saved them as
// freed; nothing while Keep is set.
func (x *Extractor) freeAll(rs []Range) error {
	if x.Keep {
		return nil
	}
	rs = merge(rs) // reach overlaps neighbours: one call per run, not per Entry
	if x.Freeing != nil {
		if err := x.Freeing(rs); err != nil {
			return err
		}
	}
	for _, r := range rs {
		if err := x.f.Free(r.Start, r.End-r.Start); err != nil {
			return err
		}
	}
	return nil
}

// syncFile flushes a file's data to disk. Tests watch its calls.
var syncFile = (*os.File).Sync

// flusher flushes the files an Extractor wrote to disk and then puts them in
// place, a few at once on goroutines of their own, so extracting goes on
// meanwhile. An Entry's bytes may only be freed once its files are flushed:
// a crash would otherwise lose both. Each file counts under its Entry.
type flusher struct {
	mu   sync.Mutex
	cond *sync.Cond
	busy map[int]int   // files not flushed yet, by Entry
	errs map[int]error // the first failure, by Entry
	slot chan struct{} // one per file being flushed
}

// flushers is how many files are flushed at once.
const flushers = 4

func (f *flusher) init() {
	f.cond = sync.NewCond(&f.mu)
	f.busy, f.errs, f.slot = map[int]int{}, map[int]error{}, make(chan struct{}, flushers)
}

// finish flushes Entry i's checked file out and then puts it in place (see
// finish) on a goroutine of its own. It waits only while flushers files are
// being flushed already.
func (x *Extractor) flush(i int, e Entry, out *os.File, path string) {
	f := &x.fl
	f.mu.Lock()
	f.busy[i]++
	f.mu.Unlock()
	f.slot <- struct{}{}
	go func() {
		err := func() (err error) {
			defer func() {
				if p := recover(); p != nil {
					out.Close() // whether finish published it is unknown: the handle goes, the file stays
					err = guard.Recovered("writing an extracted file", p)
				}
			}()
			if err = syncFile(out); err != nil {
				x.discard(path, out)
				return err
			}
			return x.finish(e, out, path)
		}()
		<-f.slot
		f.mu.Lock()
		if err != nil && f.errs[i] == nil {
			f.errs[i] = err
		}
		if f.busy[i]--; f.busy[i] == 0 {
			delete(f.busy, i)
		}
		f.cond.Broadcast()
		f.mu.Unlock()
	}()
}

// wait waits until the files of the Entries is are flushed and in place, and
// says the first failure among them. Their failures are forgotten then.
func (f *flusher) wait(is ...int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	var err error
	for _, i := range is {
		for f.busy[i] > 0 {
			f.cond.Wait()
		}
		if err == nil {
			err = f.errs[i]
		}
		delete(f.errs, i)
	}
	return err
}

// drain waits until every file is flushed, and forgets every failure.
func (f *flusher) drain() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for len(f.busy) > 0 {
		f.cond.Wait()
	}
	clear(f.errs)
}

// extractFile writes the Entry. bad is why its bytes are wrong; err is
// any other failure.
func (x *Extractor) extractFile(ctx context.Context, i int, e Entry) (bad string, err error) {
	data, bad, err := x.header(e)
	if bad != "" || err != nil {
		return bad, err
	}
	path := x.path(i)
	out, err := x.create(path)
	if err != nil {
		return "", err
	}
	bad, err = copyEntry(ctx, e, io.NewSectionReader(x.f, data, e.CompressedSize), out)
	if bad != "" || err != nil {
		x.discard(path, out)
		return bad, err
	}
	x.flush(i, e, out, path)
	return "", nil
}

// header reads the Entry's local header: where its data starts.
func (x *Extractor) header(e Entry) (data int64, bad string, err error) {
	var h [localLen]byte
	if _, err := x.f.ReadAt(h[:], e.Start); err != nil {
		return 0, "", err
	}
	le := binary.LittleEndian
	if le.Uint32(h[:]) != sigLocal {
		return 0, "its header is wrong", nil
	}
	data = e.Start + localLen + int64(le.Uint16(h[26:])) + int64(le.Uint16(h[28:]))
	if data+e.CompressedSize > e.End {
		return 0, "its header is wrong", nil
	}
	return data, "", nil
}

// zstdMaxWindow is the biggest Zstandard window DMS² decodes with: the
// highest levels (--ultra -22) and long mode (--long) use 128 MiB.
const zstdMaxWindow = 256 << 20

// zstdFits turns down an Entry whose first Zstandard frame needs a window
// over zstdMaxWindow or a dictionary. Anything else wrong with the header is
// left to the decoder, as bytes that came out wrong.
func zstdFits(e Entry, br *bufio.Reader) error {
	b, _ := br.Peek(18) // the longest frame header
	if len(b) < 6 || binary.LittleEndian.Uint32(b) != 0xfd2fb528 {
		return nil // a skippable frame first, or not Zstandard at all
	}
	fhd := b[4]
	single := fhd&0x20 != 0
	dictLen := [4]int{0, 1, 2, 4}[fhd&3]
	fcsLen := [4]int{0, 2, 4, 8}[fhd>>6]
	if fcsLen == 0 && single {
		fcsLen = 1
	}
	at := 5
	var window uint64
	if !single {
		exp, mantissa := uint64(b[5]>>3), uint64(b[5]&7)
		base := uint64(1) << (10 + exp)
		window = base + base/8*mantissa
		at++
	}
	if dictLen > 0 {
		if len(b) < at+dictLen {
			return nil
		}
		var id uint32
		for i := dictLen - 1; i >= 0; i-- {
			id = id<<8 | uint32(b[at+i])
		}
		if id != 0 {
			return unsupported("%s needs a Zstandard dictionary, which isn't in the archive", e.Name)
		}
		at += dictLen
	}
	if single {
		if len(b) < at+fcsLen {
			return nil
		}
		for i := fcsLen - 1; i >= 0; i-- {
			window = window<<8 | uint64(b[at+i])
		}
		if fcsLen == 2 {
			window += 256
		}
	}
	if window > zstdMaxWindow {
		return unsupported("%s was compressed with a %d MiB Zstandard window, more than the %d MiB DMS² extracts with", e.Name, window>>20, zstdMaxWindow>>20)
	}
	return nil
}

// inflateBuf is how much of the archive a deflate decoder reads at once.
const inflateBuf = 128 << 10

// copyEntry decompresses the Entry's data from src into out and checks its
// size and CRC32. bad is why its bytes are wrong; err is any other failure.
func copyEntry(ctx context.Context, e Entry, src io.Reader, out *os.File) (bad string, err error) {
	switch e.Method {
	case Deflate:
		// A bufio of its own: a SectionReader has no ReadByte, so the decoder
		// would read the archive 4 KiB at a time.
		input := bufio.NewReaderSize(src, int(min(inflateBuf, e.CompressedSize+1)))
		fr, openErr := decoderCall(func() (io.ReadCloser, error) { return flate.NewReader(input), nil })
		if openErr != nil {
			return "", openErr
		}
		defer closeDecoder(fr.Close, &err)
		src = decoderReader{fr}
	case Deflate64:
		fr := deflate64.NewReader(bufio.NewReaderSize(src, int(min(inflateBuf, e.CompressedSize+1))))
		defer fr.Close()
		src = fr
	case Zstd, zstdOld:
		// What the decoder would only report as an error like any other:
		// bytes that are right but can't be decoded here. Fetching them
		// again wouldn't help, so the download stops and says why.
		br := bufio.NewReader(src)
		if err := zstdFits(e, br); err != nil {
			return "", err
		}
		// One goroutine-free decoder, and no bigger window than
		// zstdMaxWindow: a frame can ask for gigabytes.
		zr, openErr := decoderCall(func() (*zstd.Decoder, error) {
			return zstd.NewReader(br, zstd.WithDecoderConcurrency(1), zstd.WithDecoderLowmem(true),
				zstd.WithDecoderMaxWindow(zstdMaxWindow))
		})
		if openErr != nil {
			return "", openErr
		}
		defer closeDecoder(func() error { zr.Close(); return nil }, &err)
		src = decoderReader{zr}
	}
	if e.Size < 0 {
		return "its size is wrong", nil // a RAR's header can say anything
	}
	// One byte more than it should have shows a size that's too big, without
	// writing more than that.
	src = io.LimitReader(src, min(e.Size, math.MaxInt64-1)+1)
	sum := crc32.NewIEEE()
	// Small files get small buffers: 100k of them would otherwise zero 50 GB.
	bufLen := int(min(e.Size, 256<<10-1) + 1) // not e.Size+1: a RAR header can say 2^63-1
	w := bufio.NewWriterSize(io.MultiWriter(out, sum), bufLen)
	buf := make([]byte, bufLen)
	var n int64
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		k, rerr := src.Read(buf)
		if k > 0 {
			if _, err := w.Write(buf[:k]); err != nil {
				return "", err
			}
			n += int64(k)
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			if errors.Is(rerr, errDecoderPanic) || fileError(rerr) {
				return "", rerr // reading the archive file failed, not its bytes
			}
			return "its data can't be decompressed", nil
		}
	}
	if err := w.Flush(); err != nil {
		return "", err
	}
	switch {
	case n != e.Size:
		return fmt.Sprintf("it came out %d bytes long instead of %d", n, e.Size), nil
	case !e.noCRC && sum.Sum32() != e.CRC32:
		return "its checksum doesn't match", nil
	}
	return "", nil
}

// fileError: err came from reading the archive file, not from its bytes being
// wrong. The decompressors pass those on as they are.
func fileError(err error) bool {
	if errors.Is(err, errStopped) || errors.Is(err, errNoRoom) {
		return true
	}
	var pe *os.PathError
	return errors.As(err, &pe)
}

// restoreFolderTimes gives the done folder Entries among touched their times
// back, as writing into a folder changes its time.
func (x *Extractor) restoreFolderTimes(touched map[string]bool) {
	for p := range touched {
		if i, ok := x.folders[strings.ToLower(p)]; ok && x.done[i] {
			t := x.a.Entries[i].Modified
			x.setFolderTime(x.path(i), t)
		}
	}
}

// wrongPassword: in an encrypted archive, the first Entry that comes out wrong
// is the password's fault, not the bytes', so nothing is fetched again.
// shortcut: wrong bytes in that first Entry ask for the password again too;
// telling them apart needs a check the archive formats don't all have.
func (x *Extractor) wrongPassword(bad string, ready []int) bool {
	return bad != "" && x.a.encrypted && !slices.Contains(x.done, true) && len(ready) == 0
}
