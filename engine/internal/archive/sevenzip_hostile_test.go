package archive

import (
	"bytes"
	"errors"
	"fmt"
	"hash/crc32"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/bodgit/sevenzip"
)

func szOf(name, data string) szFile {
	return szFile{name: name, data: []byte(data), crc: crc32.ChecksumIEEE([]byte(data))}
}

// extract7zHere reads a 7z written by hand and extracts it into parent/out.
func extract7zHere(t *testing.T, b []byte, parent string) (*Archive, Result, error) {
	t.Helper()
	d := newDownload(t, b)
	size := int64(len(b))
	d.arrive(0, size)
	a, err := Read(d.f, size)
	if err != nil {
		return nil, Result{}, err
	}
	out := filepath.Join(parent, "out")
	if err := os.MkdirAll(out, 0o755); err != nil {
		t.Fatal(err)
	}
	x := extractor(t, a, d.f, out)
	defer x.Close()
	return a, extract(t, x, d.missing), nil
}

func TestAHandWrittenSevenZipIsReadAndExtracted(t *testing.T) {
	t.Parallel()
	b := sevenZipBytes(szOf("a.txt", "hello"), szOf("d/b.txt", "world"), szFile{name: "d", empty: true, dir: true})
	parent := t.TempDir()
	a, res, err := extract7zHere(t, b, parent)
	if err != nil || len(res.Failed) > 0 {
		t.Fatalf("%v %v", err, res.Failed)
	}
	if a.Total != 10 {
		t.Fatalf("Total %d", a.Total)
	}
	if got, _ := os.ReadFile(filepath.Join(parent, "out", "d", "b.txt")); string(got) != "world" {
		t.Fatalf("b.txt is %q", got)
	}
}

// A name that would land outside the folder is refused at Read; any other is
// kept inside it. Nothing is written beside the folder.
func TestHostileSevenZipNamesNeverWriteOutsideTheFolder(t *testing.T) {
	t.Parallel()
	names := []string{
		"..", "../x", `..\x`, `C:\x`, `\\?\C:\x`, `\\server\share\x`, "CON", "x/./../y", "nul\x00.txt",
		"a\u202eb.exe", "a:b", "a:b:$DATA", "/abs", "x/../../y",
	}
	for _, name := range names {
		for _, dir := range []bool{false, true} {
			t.Run(fmt.Sprintf("%q dir=%v", name, dir), func(t *testing.T) {
				f := szOf(name, "payload")
				if dir {
					f = szFile{name: name, empty: true, dir: true}
				}
				parent := t.TempDir()
				a, _, err := extract7zHere(t, sevenZipBytes(f), parent)
				if err != nil {
					var u *Unsupported
					if !errors.As(err, &u) {
						t.Fatalf("got %v, want an Unsupported reason", err)
					}
				} else {
					for _, e := range a.Entries {
						if strings.ContainsAny(e.Name, ":\x00\u202e") || strings.HasPrefix(e.Name, "/") || strings.Contains(e.Name, "..") {
							t.Errorf("%q was kept as %q", name, e.Name)
						}
					}
				}
				for _, p := range filesUnder(t, parent) {
					if p != "out" && !strings.HasPrefix(p, "out/") {
						t.Errorf("%q wrote %q outside the folder", name, p)
					}
				}
			})
		}
	}
}

// A header that says a huge size for a tiny packed stream, with a CRC of 0
// (which DMS² reads as no CRC): the size is what the room check sees, and the
// entry fails on its length without leaving a file.
func TestASevenZipThatUnpacksToLessThanItSaysFailsItsEntry(t *testing.T) {
	t.Parallel()
	f := szFile{name: "bomb.bin", data: []byte("tiny"), usize: 1 << 50}
	parent := t.TempDir()
	a, res, err := extract7zHere(t, sevenZipBytes(f), parent)
	if err != nil {
		t.Fatal(err)
	}
	if a.Total != 1<<50 {
		t.Fatalf("Total %d: the room check must see the declared size", a.Total)
	}
	if len(res.Failed) != 1 || len(res.Done) != 0 {
		t.Fatalf("failed %d, done %d", len(res.Failed), len(res.Done))
	}
	if got := filesUnder(t, parent); len(got) != 1 {
		t.Fatalf("left %v", got)
	}
	// Past what any drive holds, it is turned down at Read, before any extraction.
	f.usize = 1 << 62
	b := sevenZipBytes(f)
	d := newDownload(t, b)
	d.arrive(0, int64(len(b)))
	if _, err := Read(d.f, int64(len(b))); err == nil {
		t.Fatal("read a 7z that unpacks to 2^62 bytes")
	}
}

// A link set through the attributes is turned down (Unix mode bits), and a
// Windows reparse point or hard-link attribute is written as the plain file it
// is in the archive: nothing in the output is a link.
func TestSevenZipLinksSetThroughAttributesAreNotMade(t *testing.T) {
	t.Parallel()
	const unixExt, reparse = 0x8000, 0x400
	symlink := unixExt | 0o120777<<16
	b := sevenZipBytes(szFile{name: "l", data: []byte("/etc/passwd"), attr: uint32(symlink)})
	if _, _, err := extract7zHere(t, b, t.TempDir()); err == nil || !strings.Contains(err.Error(), "link") {
		t.Fatalf("a Unix symlink: %v, want the link reason", err)
	}
	for name, attr := range map[string]uint32{"reparse point": reparse, "reparse and archive": reparse | 0x20, "hard link mode": unixExt | 0o100644<<16} {
		f := szOf("l", "target")
		f.attr = attr
		parent := t.TempDir()
		_, res, err := extract7zHere(t, sevenZipBytes(f), parent)
		if err != nil || len(res.Failed) > 0 {
			t.Fatalf("%s: %v %v", name, err, res.Failed)
		}
		fi, err := os.Lstat(filepath.Join(parent, "out", "l"))
		if err != nil || !fi.Mode().IsRegular() {
			t.Fatalf("%s: %v %v, want a regular file", name, fi, err)
		}
	}
}

// An anti-item (an empty-stream entry that says "delete this") deletes
// nothing: the library doesn't read the property, so the archive is turned down.
func TestASevenZipAntiItemIsTurnedDownAndDeletesNothing(t *testing.T) {
	t.Parallel()
	for _, dir := range []bool{false, true} {
		b := sevenZipBytes(szOf("keep.txt", "keep"), szFile{name: "gone.txt", empty: true, dir: dir, anti: true})
		parent := t.TempDir()
		out := filepath.Join(parent, "out")
		os.MkdirAll(out, 0o755)
		os.WriteFile(filepath.Join(out, "gone.txt"), []byte("mine"), 0o644)
		if _, _, err := extract7zHere(t, b, parent); err == nil {
			t.Fatalf("dir=%v: an archive with an anti-item was read; pin what it does instead", dir)
		}
		if got, _ := os.ReadFile(filepath.Join(out, "gone.txt")); string(got) != "mine" {
			t.Fatalf("dir=%v: an anti-item deleted or changed a file", dir)
		}
	}
}

// 100,000 folders deep is read in bounded time; extracting it fails on the
// path's length (or is made), never hangs or writes outside the folder.
func TestAHundredThousandNestedFoldersAreBounded(t *testing.T) {
	t.Parallel()
	name := strings.Repeat("a/", 100_000) + "f"
	b := sevenZipBytes(szOf(name, "x"))
	parent := t.TempDir()
	start := time.Now()
	_, _, _ = extract7zHere(t, b, parent)
	if took := time.Since(start); took > 20*time.Second {
		t.Fatalf("took %v", took)
	}
	for _, p := range filesUnder(t, parent) {
		if p != "out" && !strings.HasPrefix(p, "out/") {
			t.Fatalf("wrote %q outside the folder", p)
		}
	}
}

// build7z reads fields of the sevenzip package that aren't its to give: a
// library that stops having them is an error for that archive, never a panic.
// A nil File in the list stands for what a changed library would break.
func TestBuild7zFailsTheArchiveWhenTheLibraryBreaksItsAssumptions(t *testing.T) {
	t.Parallel()
	a, err := build7z(&sevenzip.Reader{File: []*sevenzip.File{nil}}, 0, false)
	if a != nil || !errors.Is(err, errNot7z) {
		t.Fatalf("%v, %v, want errNot7z", a, err)
	}
}

// The fields build7z reflects on are in the pinned sevenzip version. A bump
// that renames one fails here, not in the field. (Ticket 13 pins the version.)
func TestTheSevenZipFieldsDMSReadsStillExist(t *testing.T) {
	t.Parallel()
	rt := reflect.TypeOf((*sevenzip.Reader)(nil)).Elem()
	for _, name := range []string{"start", "si"} {
		if _, ok := rt.FieldByName(name); !ok {
			t.Errorf("sevenzip.Reader has no field %s", name)
		}
	}
	si, _ := rt.FieldByName("si")
	for _, name := range []string{"packInfo", "unpackInfo"} {
		if _, ok := si.Type.Elem().FieldByName(name); !ok {
			t.Errorf("streamsInfo has no field %s", name)
		}
	}
	fh, _ := reflect.TypeOf((*sevenzip.File)(nil)).Elem().FieldByName("FileHeader")
	if f, ok := fh.Type.FieldByName("isEmptyStream"); !ok || f.Type.Kind() != reflect.Bool {
		t.Errorf("FileHeader has no bool field isEmptyStream")
	}
	// And they hold what the code takes them for, on a real archive.
	b := sevenZipBytes(szOf("a", "x"), szFile{name: "e", empty: true})
	d := newDownload(t, b)
	d.arrive(0, int64(len(b)))
	a, err := Read(d.f, int64(len(b)))
	if err != nil || a.z == nil || len(a.z.files) != 2 || a.z.files[1].block != -1 {
		t.Fatalf("%v %v: the empty file isn't read as having no block", a, err)
	}
}

// A list of files with no streams info, whose first file isn't an empty one,
// made the library dereference nil (found by FuzzReadSevenZip). It is one
// archive that can't be read, not the engine's crash.
func TestASevenZipFilesListWithNoStreamsDoesNotPanic(t *testing.T) {
	t.Parallel()
	b := []byte("7z\xbc\xaf'\x1c00i\xb6\x8a_\n\x00\x00\x00\x00\x00\x00\x00`\x00\x00\x00\x00\x00\x00\x00kQ\x0fy0000000000\x01\x04\x00\x050\x00\x00")
	if _, err := Read(bytes.NewReader(b), int64(len(b))); err == nil {
		t.Fatal("read it")
	}
}
