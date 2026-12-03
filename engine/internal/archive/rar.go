package archive

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/nwaples/rardecode/v2"

	"downloadmanagersquared/engine/internal/winutil"
)

var (
	rar4Sig = []byte("Rar!\x1a\x07\x00")
	rar5Sig = []byte("Rar!\x1a\x07\x01\x00")
)

// methodRar marks the one Entry of a RAR: the whole archive, which has no
// list of files to read first, decompressed front to back.
const methodRar uint16 = 0xfffe

// rarMaxDict is the largest dictionary DMS² decompresses with: WinRAR's
// default is 32 MB, and the decoder takes this much memory.
const rarMaxDict = 1 << 30

// rarVersion is 4 or 5 for a RAR signature at the front, else 0.
func rarVersion(r io.ReaderAt) int {
	b := make([]byte, len(rar5Sig))
	n, _ := r.ReadAt(b, 0)
	switch {
	case n >= len(rar5Sig) && bytes.Equal(b, rar5Sig):
		return 5
	case n >= len(rar4Sig) && bytes.Equal(b[:len(rar4Sig)], rar4Sig):
		return 4
	}
	return 0
}

var (
	errNotRar  = &Unsupported{Reason: "It isn't a RAR file, or its first files can't be read"}
	errNoRoom  = unsupported("There is not enough room on the drive for what it unpacks to")
	errRarDict = unsupported("It was packed with a dictionary over %d MB, more than DMS² extracts with", rarMaxDict>>20)
)

// mainFlags reads a RAR's main header: whether it is one volume of several,
// and whether its headers are encrypted.
func mainFlags(front []byte, ver int) (volume, encrypted bool, err error) {
	if ver == 4 {
		// CRC16, type 0x73, flags: 0x0001 volume, 0x0080 encrypted headers.
		h := front[len(rar4Sig):]
		if len(h) < 5 || h[2] != 0x73 {
			return false, false, errNotRar
		}
		f := binary.LittleEndian.Uint16(h[3:])
		return f&0x0001 != 0, f&0x0080 != 0, nil
	}
	h := front[len(rar5Sig):]
	if len(h) < 4 {
		return false, false, errNotRar
	}
	h = h[4:] // CRC32
	vint := func() uint64 {
		var v uint64
		for i := 0; i < 10 && len(h) > 0; i++ {
			b := h[0]
			h = h[1:]
			v |= uint64(b&0x7f) << (7 * i)
			if b&0x80 == 0 {
				return v
			}
		}
		err = errNotRar
		return 0
	}
	vint() // header size
	typ, flags := vint(), vint()
	if typ == 4 {
		return false, true, nil // an encryption header first: the headers are encrypted
	}
	if typ != 1 {
		return false, false, errNotRar
	}
	if flags&1 != 0 {
		vint() // extra area size
	}
	if flags&2 != 0 {
		vint() // data size
	}
	arc := vint()
	return arc&1 != 0, false, err
}

// readRar checks what the front of a RAR says: not a volume, not encrypted,
// and a first file DMS² can decompress. The rest is only known as it is
// extracted, so its one Entry is the whole archive and nothing is renamed or
// taken as the Root.
func readRar(r io.ReaderAt, size int64, ver int, password string, set bool) (*Archive, error) {
	front := make([]byte, min(HeadLen, size))
	n, err := r.ReadAt(front, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	front = front[:n]
	volume, encrypted, err := mainFlags(front, ver)
	switch {
	case err != nil:
		return nil, err
	case encrypted && password == "":
		return nil, errPassword
	case volume && !set:
		return nil, errSplit
	}
	rr, err := decoderCall(func() (*rardecode.Reader, error) {
		return rardecode.NewReader(bytes.NewReader(front), rarOptions(password)...)
	})
	if errors.Is(err, errDecoderPanic) {
		return nil, err
	}
	if errors.Is(err, rardecode.ErrBadPassword) {
		return nil, ErrWrongPassword
	}
	if err != nil {
		return nil, errNotRar
	}
	h, err := decoderCall(rr.Next)
	whole := int64(len(front)) == size
	switch {
	case errors.Is(err, rardecode.ErrBadPassword):
		return nil, ErrWrongPassword
	case errors.Is(err, rardecode.ErrArchiveEncrypted), err == nil && h.Encrypted && password == "":
		return nil, errPassword
	case errors.Is(err, rardecode.ErrDictionaryTooLarge):
		return nil, errRarDict
	case errors.Is(err, errDecoderPanic):
		return nil, err
	case err != nil && whole && !errors.Is(err, io.EOF):
		return nil, errNotRar
	}
	// Bytes the decompressor holds back while they wait to be freed: all of
	// a small archive, which is extracted once it is all there.
	margin := size
	if size > LargeEntry {
		margin = 2 * FreeStep
	}
	e := Entry{Name: "the archive", Stored: "the archive", Method: methodRar, CompressedSize: size, Size: size, Start: 0, End: size}
	// Total is a guess: the files' sizes are only known as they come.
	return &Archive{Entries: []Entry{e}, DirStart: size, Total: size, LargestCompressed: margin, rar: true,
		password: password, encrypted: encrypted || err == nil && h.Encrypted}, nil
}

func rarOptions(password string) []rardecode.Option {
	o := []rardecode.Option{rardecode.MaxDictionarySize(rarMaxDict)}
	if password != "" {
		o = append(o, rardecode.Password(password))
	}
	return o
}

// rarState is what a RAR's extraction has found so far: its files are only
// known as they come.
type rarState struct {
	files atomic.Int64
	seen  map[string]bool      // folded names of the files extracted
	dirs  map[string]time.Time // folders made, by path, with their times
	made  []string             // paths of the files put in place, removed if the drive fills
}

// freeSpace is winutil.FreeSpace; tests set it to say how much room there is.
var freeSpace = winutil.FreeSpace

// rarReserve is the room a RAR's extraction leaves free on the drive.
var rarReserve int64 = 256 << 20

// roomReader fails with errNoRoom once the drive under dir has less than
// rarReserve free. A RAR gives no sizes up front (a hostile one claims any),
// so the room is looked at every FreeStep bytes written, across its files.
type roomReader struct {
	r       io.Reader
	dir     string
	written *int64
}

func (g roomReader) Read(p []byte) (int, error) {
	n, err := g.r.Read(p)
	was := *g.written / FreeStep
	*g.written += int64(n)
	if err == nil && *g.written/FreeStep != was {
		if free, ferr := freeSpace(g.dir); ferr == nil && free < rarReserve {
			return n, errNoRoom
		}
	}
	return n, err
}

func newRarExtractor(x *Extractor, done []int64) (*Extractor, error) {
	s := &blockExtract{gate: newGate(x.f), prepared: true, rar: &rarState{seen: map[string]bool{}, dirs: map[string]time.Time{}}}
	s.decode = x.decodeRar
	x.z = s
	for _, st := range done {
		if st == x.a.Entries[0].Start {
			x.done[0] = true
		}
	}
	x.skipDone()
	return x, nil
}

// extractRar is Extract for a RAR: its one Entry once it is all on disk, or,
// large, as its bytes arrive.
func (x *Extractor) extractRar(ctx context.Context, missing []Range) (Result, error) {
	var r Result
	defer x.skipDone()
	if x.done[0] {
		return r, nil
	}
	e := x.a.Entries[0]
	var bad string
	var err error
	if large(e) {
		var finished bool
		bad, finished, err = x.blockStep(0, missing, &r)
		if err != nil || r.More || !finished && bad == "" {
			return r, err
		}
	} else {
		if !onDisk(missing, e.Start, e.End) {
			return r, nil
		}
		if bad, err = x.decodeRar(ctx, 0); err != nil {
			return r, err
		}
	}
	if bad != "" {
		x.fl.wait(0) // its files before the wrong one are let finish
	}
	if x.wrongPassword(bad, nil) {
		return r, ErrWrongPassword
	}
	if bad != "" {
		r.Failed = append(r.Failed, &Failure{Entry: e, Range: Range{e.Start, e.End}, Reason: bad})
		return r, nil
	}
	return r, x.settle([]int{0}, &r)
}

// decodeRar decompresses the whole RAR into the output folder, each file
// checked by the decoder and put in place. bad is why its bytes are wrong.
func (x *Extractor) decodeRar(ctx context.Context, _ int) (bad string, err error) {
	s := x.z.rar
	var written int64
	defer func() {
		if bad != "" || err != nil {
			x.fl.wait(0) // files already handed over finish before the caller goes on
		}
		if errors.Is(err, errNoRoom) {
			for _, p := range s.made {
				x.out.Remove(p) // the drive is full: what it got is junk
			}
			s.made = nil
		}
	}()
	var rr interface {
		io.Reader
		Next() (*rardecode.FileHeader, error)
	}
	if p := x.a.volumes; p != nil {
		// The name only starts the decompressor's count: volumeFS opens each part by its number.
		rc, openErr := decoderCall(func() (*rardecode.ReadCloser, error) {
			return rardecode.OpenReader("v.part1.rar", append(rarOptions(x.a.password), rardecode.FileSystem(&volumeFS{p, x.z.gate}))...)
		})
		if openErr != nil {
			return rarBad(openErr)
		}
		defer closeDecoder(rc.Close, &err)
		rr = rc
	} else {
		r, err := decoderCall(func() (*rardecode.Reader, error) {
			return rardecode.NewReader(io.NewSectionReader(x.z.gate, 0, x.a.Entries[0].End), rarOptions(x.a.password)...)
		})
		if err != nil {
			return rarBad(err)
		}
		rr = r
	}
	names := outputNames{} // each decoding attempt starts at the front
	for {
		h, err := decoderCall(rr.Next)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return rarBad(err)
		}
		if h.Encrypted && x.a.password == "" {
			return "", errPassword
		}
		name, _, err := cleanName(h.Name)
		if err != nil || name == "" {
			if err == nil {
				err = errNoName
			}
			return "", err // a name that can't be made safe: the extraction stops
		}
		rel := name
		if h.Mode()&os.ModeSymlink != 0 || h.LinkType != 0 {
			log.Printf("archive: skipped a link")
			continue
		}
		if err := names.reserve(rel, h.IsDir); err != nil {
			return "", err
		}
		if h.IsDir {
			path := filepath.FromSlash(rel)
			if err := x.mkdir(path); err != nil {
				return "", err
			}
			s.dirs[path] = h.ModificationTime
			continue
		}
		key := strings.ToLower(rel)
		if strings.HasSuffix(key, PartSuffix) {
			return "", unsupported("A file in it is named like the files DMS² hasn't finished extracting (%s)", name)
		}
		path := filepath.FromSlash(rel)
		if err := names.reserve(filepath.ToSlash(tempPath(path)), false); err != nil {
			return "", err
		}
		out, err := x.create(path)
		if err != nil {
			return "", err
		}
		e := Entry{Name: name, Size: h.UnPackedSize, noCRC: true, Modified: h.ModificationTime, ReadOnly: h.Mode().Perm()&0o200 == 0}
		if h.UnKnownSize {
			e.Size = 1<<63 - 2
		}
		bad, err := copyEntry(ctx, e, roomReader{decoderReader{rr}, x.dir, &written}, out)
		if h.UnKnownSize && strings.HasPrefix(bad, "it came out") {
			bad = "" // no size to check it by: the decoder's checksum did
		}
		if bad != "" || err != nil {
			x.discard(path, out)
			if err != nil {
				if b, e2 := rarBad(err); b != "" {
					return b, e2
				}
			}
			return bad, err
		}
		x.flush(0, e, out, path)
		s.made = append(s.made, path)
		if !s.seen[key] {
			s.seen[key] = true
			s.files.Add(1)
		}
	}
	// Its files in place first: putting them there changes their folders' times.
	if err := x.fl.wait(0); err != nil {
		return "", err
	}
	for path, t := range s.dirs {
		if !t.IsZero() {
			x.setFolderTime(path, t)
		}
	}
	return "", nil
}

// rarBad sorts a decoder error: bytes that are wrong (fetched again), the
// file being read failing, or an archive DMS² can't extract.
func rarBad(err error) (bad string, _ error) {
	switch {
	case errors.Is(err, errDecoderPanic), fileError(err):
		return "", err
	case errors.Is(err, rardecode.ErrBadPassword):
		return "", ErrWrongPassword
	case errors.Is(err, rardecode.ErrArchiveEncrypted), errors.Is(err, rardecode.ErrArchivedFileEncrypted):
		return "", errPassword
	case errors.Is(err, rardecode.ErrDictionaryTooLarge):
		return "", errRarDict
	case errors.Is(err, rardecode.ErrMultiVolume):
		return "", errSplit
	case errors.Is(err, rardecode.ErrBadFileChecksum):
		return "its checksum doesn't match", nil
	}
	return "its data can't be decompressed", nil
}
