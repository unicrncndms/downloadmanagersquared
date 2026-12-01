package archive

import (
	"bytes"
	"compress/flate"
	"context"
	"errors"
	"fmt"
	"hash/crc32"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
)

// hostileEntry is one entry of a ZIP written by hand, so its central
// directory can say what its data doesn't.
type hostileEntry struct {
	name   string
	method uint16
	data   []byte // the stored bytes (compressed, for a method that compresses)
	usize  uint64 // what the central directory says it unpacks to
	crc    uint32
}

// hostileZip lays out local headers and data, then a central directory with
// the sizes the entries claim (in ZIP64 extra fields when they don't fit 32 bits),
// then the end record (and ZIP64 end records when zip64 is set).
func hostileZip(entries []hostileEntry, zip64 bool) []byte {
	var b, cd []byte
	for _, e := range entries {
		at := uint64(len(b))
		b = le32(b, 0x04034b50)
		b = le16(b, 45)
		b = le16(b, 0)
		b = le16(b, e.method)
		b = le32(b, 0) // time, date
		b = le32(b, e.crc)
		b = le32(b, uint32(len(e.data)))
		b = le32(b, uint32(min(e.usize, 0xffffffff)))
		b = le16(b, uint16(len(e.name)))
		b = le16(b, 0)
		b = append(b, e.name...)
		b = append(b, e.data...)

		var extra []byte
		usize := uint32(e.usize)
		if e.usize >= 0xffffffff {
			usize = 0xffffffff
			extra = le64(le16(le16(nil, 1), 8), e.usize)
		}
		cd = le32(cd, 0x02014b50)
		cd = le16(cd, 45)
		cd = le16(cd, 45)
		cd = le16(cd, 0)
		cd = le16(cd, e.method)
		cd = le32(cd, 0)
		cd = le32(cd, e.crc)
		cd = le32(cd, uint32(len(e.data)))
		cd = le32(cd, usize)
		cd = le16(cd, uint16(len(e.name)))
		cd = le16(cd, uint16(len(extra)))
		cd = le16(cd, 0)
		cd = le16(cd, 0)
		cd = le16(cd, 0)
		cd = le32(cd, 0)
		cd = le32(cd, uint32(at))
		cd = append(cd, e.name...)
		cd = append(cd, extra...)
	}
	dirAt := uint64(len(b))
	b = append(b, cd...)
	if zip64 {
		recAt := uint64(len(b))
		b = le32(b, 0x06064b50)
		b = le64(b, 44)
		b = le16(b, 45)
		b = le16(b, 45)
		b = le32(b, 0)
		b = le32(b, 0)
		b = le64(b, uint64(len(entries)))
		b = le64(b, uint64(len(entries)))
		b = le64(b, uint64(len(cd)))
		b = le64(b, dirAt)
		b = le32(b, 0x07064b50)
		b = le32(b, 0)
		b = le64(b, recAt)
		b = le32(b, 1)
	}
	b = le32(b, 0x06054b50)
	b = le16(b, 0)
	b = le16(b, 0)
	b = le16(b, uint16(len(entries)))
	b = le16(b, uint16(len(entries)))
	b = le32(b, uint32(len(cd)))
	b = le32(b, uint32(dirAt))
	b = le16(b, 0)
	return b
}

func storedEntry(name string, data string) hostileEntry {
	return hostileEntry{name: name, data: []byte(data), usize: uint64(len(data)), crc: crc32.ChecksumIEEE([]byte(data))}
}

// files lists every file and folder under root, relative to it.
func filesUnder(t *testing.T, root string) []string {
	t.Helper()
	var found []string
	filepath.WalkDir(root, func(p string, _ os.DirEntry, err error) error {
		if err == nil && p != root {
			rel, _ := filepath.Rel(root, p)
			found = append(found, filepath.ToSlash(rel))
		}
		return nil
	})
	return found
}

// A name that would land outside the folder is refused at Read; any other is
// kept inside it by Extract, and nothing at all appears beside the folder.
func TestHostileZipNamesNeverWriteOutsideTheFolder(t *testing.T) {
	t.Parallel()
	names := []string{
		"../x", `..\x`, `C:\x`, `\\?\C:\x`, `\\server\share\x`, "CON", "x/./../y",
		"nul\x00.txt", "a\u202eb.exe", "a:b", "a:b:$DATA", "x/CON.txt", "..", `x\..\..\y`, "/abs", "COM1:",
	}
	for _, name := range names {
		t.Run(fmt.Sprintf("%q", name), func(t *testing.T) {
			parent := t.TempDir()
			out := filepath.Join(parent, "out")
			if err := os.Mkdir(out, 0o755); err != nil {
				t.Fatal(err)
			}
			data := hostileZip([]hostileEntry{storedEntry(name, "payload")}, false)
			d := newDownload(t, data)
			size := int64(len(data))
			d.arrive(0, size)
			a, err := Read(d.f, size)
			if err != nil {
				var u *Unsupported
				if !errors.As(err, &u) {
					t.Fatalf("got %v, want an Unsupported reason", err)
				}
			} else {
				x := extractor(t, a, d.f, out)
				defer x.Close()
				extract(t, x, d.missing)
				for _, e := range a.Entries {
					if strings.ContainsAny(e.Name, ":\x00\u202e") || strings.HasPrefix(e.Name, "/") || strings.Contains(e.Name, "..") {
						t.Errorf("%q was kept as %q", name, e.Name)
					}
				}
			}
			// Everything written, anywhere under parent, is under out.
			for _, f := range filesUnder(t, parent) {
				if f != "out" && !strings.HasPrefix(f, "out/") {
					t.Errorf("%q wrote %q outside the folder", name, f)
				}
			}
		})
	}
}

// Two entries of 2^62 bytes add up to more than an int64: the sum can't wrap
// round to a small number that the free-space check then lets through.
func TestZipSizesThatOverflowTheTotalAreRefused(t *testing.T) {
	t.Parallel()
	big := func(name string) hostileEntry {
		return hostileEntry{name: name, method: Deflate, data: []byte{3, 0}, usize: 1 << 62}
	}
	for _, zip64 := range []bool{false, true} {
		b := hostileZip([]hostileEntry{big("a"), big("b")}, zip64)
		a, err := Read(bytes.NewReader(b), int64(len(b)))
		if err == nil && a.Total < 0 {
			t.Fatalf("zip64=%v: Total wrapped to %d", zip64, a.Total)
		}
		if err == nil {
			t.Fatalf("zip64=%v: read, Total %d: two 2^62 entries must be refused", zip64, a.Total)
		}
	}
}

// A ZIP that says one huge file is declared as it says: Total is what the
// free-space check goes by.
func TestZipTotalIsTheDeclaredSize(t *testing.T) {
	t.Parallel()
	b := hostileZip([]hostileEntry{{name: "bomb", method: Deflate, data: []byte{3, 0}, usize: 1 << 40}}, true)
	a, err := Read(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	if a.Total != 1<<40 {
		t.Fatalf("Total %d, want 2^40", a.Total)
	}
}

// The end records are the attacker's: whatever they claim, Read refuses
// without a panic or a huge allocation.
func TestZipEndRecordsThatLieAreRefused(t *testing.T) {
	// not parallel: it measures the whole process's allocations
	good := hostileZip([]hostileEntry{storedEntry("a", "hello")}, true)
	// Offsets in the ZIP64 end record: 40 dirSize, 48 dirStart from its start.
	rec := bytes.LastIndex(good, []byte{0x50, 0x4b, 0x06, 0x06})
	patch := func(f func(b []byte)) []byte {
		b := bytes.Clone(good)
		f(b)
		return b
	}
	cases := map[string][]byte{
		"ZIP64 dirSize larger than the file": patch(func(b []byte) { copy(b[rec+40:], le64(nil, 1<<40)) }),
		"ZIP64 dirSize beyond int64":         patch(func(b []byte) { copy(b[rec+40:], le64(nil, 1<<63+5)) }),
		"ZIP64 dirStart inside the data":     patch(func(b []byte) { copy(b[rec+48:], le64(nil, 10)) }),
		"ZIP64 dirStart past the end":        patch(func(b []byte) { copy(b[rec+48:], le64(nil, 1<<40)) }),
		"ZIP64 count of 2^60":                patch(func(b []byte) { copy(b[rec+32:], le64(nil, 1<<60)) }),
	}
	plain := hostileZip([]hostileEntry{storedEntry("a", "hello")}, false)
	pe := bytes.LastIndex(plain, []byte{0x50, 0x4b, 0x05, 0x06})
	for name, off := range map[string]int{"plain dirSize larger than the file": 12, "plain dirStart inside the data": 16} {
		b := bytes.Clone(plain)
		copy(b[pe+off:], le32(nil, 0xfffffff0))
		if off == 16 {
			copy(b[pe+off:], le32(nil, 7))
		}
		cases[name] = b
	}
	for name, b := range cases {
		t.Run(name, func(t *testing.T) {
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			a, err := Read(bytes.NewReader(b), int64(len(b)))
			runtime.ReadMemStats(&after)
			if err == nil {
				t.Fatalf("read %d entries from a lying end record", len(a.Entries))
			}
			if grew := after.TotalAlloc - before.TotalAlloc; grew > 64<<20 {
				t.Fatalf("allocated %d MiB for %d bytes", grew>>20, len(b))
			}
		})
	}
}

// A million tiny entries are read in bounded time and memory.
func TestAMillionTinyZipEntriesAreReadWithinABound(t *testing.T) {
	// not parallel: it measures the whole process's allocations
	if testing.Short() {
		t.Skip("writes 1,000,000 entries")
	}
	const count = 1_000_000
	entries := make([]hostileEntry, count)
	for i := range entries {
		entries[i] = hostileEntry{name: fmt.Sprintf("d/%07d", i)}
	}
	b := hostileZip(entries, true)
	entries = nil
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	start := time.Now()
	a, err := Read(bytes.NewReader(b), int64(len(b)))
	took := time.Since(start)
	runtime.ReadMemStats(&after)
	if err != nil || len(a.Entries) != count {
		t.Fatalf("%d entries, %v", len(a.Entries), err)
	}
	if took > 20*time.Second {
		t.Fatalf("took %v", took)
	}
	if grew := after.TotalAlloc - before.TotalAlloc; grew > 1<<30 {
		t.Fatalf("allocated %d MiB", grew>>20)
	}
	t.Logf("%d entries in %v, %d MiB allocated", count, took, (after.TotalAlloc-before.TotalAlloc)>>20)
}

func deflated(t *testing.T, b []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	w, _ := flate.NewWriter(&buf, flate.BestCompression)
	w.Write(b)
	w.Close()
	return buf.Bytes()
}

// storedBlock is a stored DEFLATE block, which Deflate64 reads the same.
func storedBlock(b []byte) []byte {
	out := []byte{1}
	out = le16(out, uint16(len(b)))
	out = le16(out, ^uint16(len(b)))
	return append(out, b...)
}

// An entry that says Size 1 but whose stream unpacks to far more stops at the
// declared size, for every method, and writes at most one byte past it.
func TestAnEntryThatUnpacksBeyondItsDeclaredSizeStopsThere(t *testing.T) {
	t.Parallel()
	zeros := make([]byte, 8<<20)
	var zbuf bytes.Buffer
	zw, _ := zstd.NewWriter(&zbuf)
	zw.Write(zeros)
	zw.Close()
	streams := map[string]struct {
		method uint16
		data   []byte
	}{
		"stored":    {Store, zeros},
		"deflate":   {Deflate, deflated(t, zeros)},
		"deflate64": {Deflate64, storedBlock(zeros[:60000])},
		"zstd":      {Zstd, zbuf.Bytes()},
	}
	for name, s := range streams {
		t.Run(name, func(t *testing.T) {
			out := discardFile(t)
			bad, err := copyEntry(context.Background(), Entry{Method: s.method, Size: 1, CompressedSize: int64(len(s.data))}, bytes.NewReader(s.data), out)
			if bad == "" || err != nil {
				t.Fatalf("bad %q, err %v: an entry longer than its size must fail", bad, err)
			}
			if fi, _ := out.Stat(); fi.Size() > 2 {
				t.Fatalf("wrote %d bytes for a declared size of 1", fi.Size())
			}
		})
	}
}

// A zip-bomb ratio (a few KB that unpack to hundreds of MB) written as the
// declared size is read at that size, so the room check sees it; unpacking it
// still writes only what it says.
func TestAHighRatioEntryIsDeclaredAtItsFullSize(t *testing.T) {
	t.Parallel()
	const size = 256 << 20
	stream := deflated(t, make([]byte, size))
	if len(stream) > 1<<20 {
		t.Fatalf("test stream is %d bytes, not a high ratio", len(stream))
	}
	b := hostileZip([]hostileEntry{{name: "bomb", method: Deflate, data: stream, usize: size}}, false)
	a, err := Read(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	if a.Total != size || a.Entries[0].CompressedSize != int64(len(stream)) {
		t.Fatalf("Total %d, compressed %d", a.Total, a.Entries[0].CompressedSize)
	}
}

// An archive inside the archive is one file in the output, not unpacked again.
func TestAnArchiveInsideAnArchiveIsNotExtractedAgain(t *testing.T) {
	t.Parallel()
	inner := goZip(t, "", goFile{name: "inner.txt", data: []byte("inner")})
	outer := goZip(t, "", goFile{name: "inner.zip", data: inner, store: true})
	dir, res := extractWhole(t, outer)
	if len(res.Failed) > 0 || len(res.Done) != 1 {
		t.Fatalf("done %d, failed %v", len(res.Done), res.Failed)
	}
	if got := filesUnder(t, dir); len(got) != 1 || got[0] != "inner.zip" {
		t.Fatalf("output %v, want only inner.zip", got)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "inner.zip")); !bytes.Equal(b, inner) {
		t.Fatal("inner.zip changed")
	}
}

// An executable and a name that is the same once Windows has folded it (case,
// a trailing dot or space) are one name: the archive is turned down, so one
// can't replace the other. The output folder is always a new one (the
// download's nameOut), so no other file can already be there.
func TestAnExecutableCantTakeTheNameOfAnotherEntry(t *testing.T) {
	t.Parallel()
	for _, other := range []string{"app.exe", "APP.EXE", "app.exe.", "app.exe ", "App.Exe"} {
		b := hostileZip([]hostileEntry{storedEntry("app.exe", "good"), storedEntry(other, "evil")}, false)
		_, err := Read(bytes.NewReader(b), int64(len(b)))
		var u *Unsupported
		if !errors.As(err, &u) || !strings.Contains(u.Reason, "same name") {
			t.Errorf("%q beside app.exe: %v, want the same-name refusal", other, err)
		}
	}
}
