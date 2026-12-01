package archive

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// extractRarHere reads a RAR written by hand and extracts it into parent/out.
func extractRarHere(t *testing.T, b []byte, parent string) (Result, error) {
	t.Helper()
	d := newDownload(t, b)
	size := int64(len(b))
	d.arrive(0, size)
	a, err := Read(d.f, size)
	if err != nil {
		return Result{}, err
	}
	out := filepath.Join(parent, "out")
	if err := os.MkdirAll(out, 0o755); err != nil {
		t.Fatal(err)
	}
	x := extractor(t, a, d.f, out)
	defer x.Close()
	return x.Extract(context.Background(), d.missing)
}

func TestAHandWrittenRarIsReadAndExtracted(t *testing.T) {
	t.Parallel()
	parent := t.TempDir()
	b := rar5Bytes(rarFile{name: "d", dir: true}, rarFile{name: "d/a.txt", data: []byte("hello")}, rarFile{name: "empty.txt"})
	res, err := extractRarHere(t, b, parent)
	if err != nil || len(res.Failed) > 0 {
		t.Fatalf("%v %v", err, res.Failed)
	}
	if got, _ := os.ReadFile(filepath.Join(parent, "out", "d", "a.txt")); string(got) != "hello" {
		t.Fatalf("a.txt is %q", got)
	}
}

// A RAR's entry names are checked as the decoder reaches them: one that would
// land outside the folder stops the extraction with a reason, any other is kept
// inside the folder. Nothing is written beside it.
func TestHostileRarNamesNeverWriteOutsideTheFolder(t *testing.T) {
	t.Parallel()
	names := []string{"../x", `..\x`, `C:\x`, `\\server\share\x`, "x/./../y", "/abs", "a:b", "a:b:$DATA", "a\u202eb.exe", "CON", "x/CON.txt", ".."}
	for _, name := range names {
		for _, dir := range []bool{false, true} {
			t.Run(fmt.Sprintf("%q dir=%v", name, dir), func(t *testing.T) {
				parent := t.TempDir()
				f := rarFile{name: name, data: []byte("payload"), dir: dir}
				if dir {
					f.data = nil
				}
				_, err := extractRarHere(t, rar5Bytes(f), parent)
				var u *Unsupported
				if err != nil && !errors.As(err, &u) {
					t.Fatalf("got %v, want nil or an Unsupported reason", err)
				}
				for _, p := range filesUnder(t, parent) {
					if p != "out" && !strings.HasPrefix(p, "out/") {
						t.Errorf("wrote %q outside the folder", p)
					}
					if strings.ContainsAny(p, ":\u202e") {
						t.Errorf("kept %q", p)
					}
				}
			})
		}
	}
}

// A dictionary above rarMaxDict is turned down at Read, before the decoder
// allocates its window.
func TestARarWithAHugeDictionaryIsTurnedDown(t *testing.T) {
	t.Parallel()
	// RAR5 dictionary: 128 KiB << bits; 15 is 4 GiB.
	_, err := extractRarHere(t, rar5Bytes(rarFile{name: "a", data: []byte("x"), method: 3, dictBits: 15, unknown: true}), t.TempDir())
	if !errors.Is(err, errRarDict) {
		t.Fatalf("%v, want errRarDict", err)
	}
	_, err = extractRarHere(t, rar5Bytes(rarFile{name: "a", data: []byte("x"), method: 3, dictBits: 0, unknown: true}), t.TempDir())
	if errors.Is(err, errRarDict) {
		t.Fatalf("a 128 KiB dictionary was turned down: %v", err)
	}
}

// Many file headers are read in bounded time and memory: Read looks at the
// front only, and the extraction handles each header as it comes.
func TestAMillionRarHeadersAreReadWithinABound(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("writes a RAR of 1,000,000 headers")
	}
	files := make([]rarFile, 1_000_000)
	for i := range files {
		files[i] = rarFile{name: fmt.Sprintf("d/%07d", i)}
	}
	b := rar5Bytes(files...)
	files = nil
	start := time.Now()
	for range 3 {
		if _, err := Read(bytes.NewReader(b), int64(len(b))); err != nil {
			t.Fatal(err)
		}
		Need(bytes.NewReader(b), int64(len(b)), TailGuess)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("took %v", took)
	}
}

func TestTwentyThousandRarFilesAreExtractedWithinABound(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("writes 22,000 files")
	}
	// Each file is created, synced and renamed: disk-bound, and a CI runner's
	// disk beside the other tests is many times slower than a PC's. So the
	// bound is the shape, not seconds: ten times the files may take ten times
	// as long, with room for noise, never the square.
	extract := func(n int) time.Duration {
		files := make([]rarFile, n)
		for i := range files {
			files[i] = rarFile{name: fmt.Sprintf("d/%05d", i), data: []byte{byte(i)}}
		}
		start := time.Now()
		res, err := extractRarHere(t, rar5Bytes(files...), t.TempDir())
		if err != nil || len(res.Failed) > 0 || len(res.Done) != 1 {
			t.Fatalf("%d files: %v, failed %d, done %d", n, err, len(res.Failed), len(res.Done))
		}
		return time.Since(start)
	}
	small := extract(2_000)
	if big := extract(20_000); big > 25*small {
		t.Fatalf("2,000 files took %v, 20,000 took %v: more than linear", small, big)
	}
}

// A link or file-copy record in a file's extra area names another file: the file
// is skipped, nothing is made that points anywhere, and the target is not read.
func TestARarRedirectRecordIsNotFollowed(t *testing.T) {
	t.Parallel()
	for redirect := uint64(1); redirect <= 5; redirect++ {
		parent := t.TempDir()
		secret := filepath.Join(parent, "secret.txt")
		os.WriteFile(secret, []byte("secret"), 0o644)
		b := rar5Bytes(rarFile{name: "link", data: []byte("x"), redirect: redirect, target: "../secret.txt"}, rarFile{name: "ok.txt", data: []byte("ok")})
		res, err := extractRarHere(t, b, parent)
		if err != nil || len(res.Failed) > 0 {
			t.Fatalf("type %d: %v %v", redirect, err, res.Failed)
		}
		if fileExists(filepath.Join(parent, "out", "link")) {
			t.Errorf("type %d: made a file or link for the record", redirect)
		}
		if got, _ := os.ReadFile(filepath.Join(parent, "out", "ok.txt")); string(got) != "ok" {
			t.Errorf("type %d: the file after it is %q", redirect, got)
		}
		if got, _ := os.ReadFile(secret); string(got) != "secret" {
			t.Errorf("type %d: the target changed", redirect)
		}
	}
}

// A size that isn't true, or an unknown one, never hangs and leaves no file.
// (A RAR that unpacks to more than the drive has room for is
// TestARarStopsAndRemovesItsFilesWhenTheDriveFills.)
func TestRarSizesThatLieOrAreUnknownDontHang(t *testing.T) {
	t.Parallel()
	cases := map[string]rarFile{
		"huge size, tiny data":   {name: "a", data: []byte("tiny"), usize: 1 << 50},
		"size 2^63-1":            {name: "a", data: []byte("tiny"), usize: 1<<63 - 1},
		"size 2^64-1":            {name: "a", data: []byte("tiny"), usize: 1<<64 - 1},
		"unknown size":           {name: "a", data: []byte("tiny"), unknown: true},
		"unknown, no data":       {name: "a", unknown: true},
		"size 1, longer data":    {name: "a", data: []byte("longer than one"), usize: 1},
		"wrong CRC":              {name: "a", data: []byte("tiny"), badCRC: true},
		"huge size, no data":     {name: "a", usize: 1 << 40},
		"huge size, unknown too": {name: "a", usize: 1 << 40, unknown: true},
	}
	for name, f := range cases {
		t.Run(name, func(t *testing.T) {
			parent := t.TempDir()
			done := make(chan struct{})
			go func() {
				defer close(done)
				extractRarHere(t, rar5Bytes(f), parent)
			}()
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Fatal("hang")
			}
			for _, p := range filesUnder(t, parent) {
				if p != "out" && p != "out/a" && !strings.HasSuffix(p, ".dms.part") {
					t.Errorf("wrote %q", p)
				}
			}
			if l := leftovers(t, parent); len(l) > 0 {
				t.Errorf("left %v", l)
			}
		})
	}
}

// Damage anywhere in the first headers (each byte set to 0xff or 0, a header
// size or a count that is huge) is an error or an entry that fails, within
// a time and with no panic.
func TestRarHeadersDamagedByteByByteAreBounded(t *testing.T) {
	t.Parallel()
	good := rar5Bytes(rarFile{name: "d/a.txt", data: []byte("hello")}, rarFile{name: "b", data: []byte("world")})
	start := time.Now()
	for i := range min(len(good), 120) {
		for _, v := range []byte{0x00, 0xff, 0x80} {
			b := bytes.Clone(good)
			b[i] = v
			func() {
				defer func() {
					if r := recover(); r != nil {
						t.Errorf("byte %d = %#x: panic %v", i, v, r)
					}
				}()
				d := newDownload(t, b)
				d.arrive(0, int64(len(b)))
				a, err := Read(d.f, int64(len(b)))
				if err != nil {
					return
				}
				x := extractor(t, a, d.f, t.TempDir())
				x.Extract(context.Background(), d.missing)
				x.Close()
			}()
		}
	}
	if took := time.Since(start); took > 60*time.Second {
		t.Fatalf("took %v", took)
	}
}
