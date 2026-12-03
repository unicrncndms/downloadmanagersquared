package archive

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// rvExtractRar reads a hand-written RAR and extracts it into out, which the
// caller may have prepared. The first Extract call is returned as is.
func rvExtractRar(t *testing.T, b []byte, out string) (Result, []Range, error) {
	t.Helper()
	d := newDownload(t, b)
	d.arrive(0, int64(len(b)))
	a, err := Read(d.f, int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	x := extractor(t, a, d.f, out)
	defer x.Close()
	r, err := x.Extract(context.Background(), d.missing)
	return r, d.missing, err
}

// Two RAR files whose names differ only by case are one output on Windows:
// the extraction must say so, not let one replace the other.
func TestReview51RarNameCollision(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out")
	os.MkdirAll(out, 0o755)
	b := rar5Bytes(rarFile{name: "A.txt", data: []byte("one")}, rarFile{name: "a.txt", data: []byte("two")})
	r, _, err := rvExtractRar(t, b, out)
	t.Logf("err %v failed %v done %v files %v", err, r.Failed, r.Done, filesUnder(t, out))
	var u *Unsupported
	if !errors.As(err, &u) {
		var got []string
		for _, p := range filesUnder(t, out) {
			c, _ := os.ReadFile(filepath.Join(out, p))
			got = append(got, p+"="+string(c))
		}
		t.Fatalf("name collision accepted without error; output %v", got)
	}
}

// A 7z digest that is defined and zero is still a checksum.
func TestReview54SevenZipDefinedZeroCRC(t *testing.T) {
	b := sevenZipBytes(szFile{name: "a.txt", data: []byte("hello"), crc: 0}) // "hello" does not have CRC 0
	parent := t.TempDir()
	_, res, err := extract7zHere(t, b, parent)
	if err == nil && len(res.Failed) == 0 {
		got, _ := os.ReadFile(filepath.Join(parent, "out", "a.txt"))
		t.Fatalf("wrong bytes published (%q) despite a defined CRC of 0; done %v", got, res.Done)
	}
}

// A folder of a resumed output that is now a junction must not be written through.
func TestReview55ResumeFollowsJunction(t *testing.T) {
	root := t.TempDir()
	out, outside := filepath.Join(root, "out"), filepath.Join(root, "outside")
	os.MkdirAll(out, 0o755)
	os.MkdirAll(outside, 0o755)
	victim := filepath.Join(outside, "f.txt")
	os.WriteFile(victim, []byte("precious"), 0o644)
	if msg, err := exec.Command("cmd", "/c", "mklink", "/J", filepath.Join(out, "sub"), outside).CombinedOutput(); err != nil {
		t.Skipf("no junction: %v %s", err, msg)
	}
	b := rar5Bytes(rarFile{name: "sub/f.txt", data: []byte("overwritten")})
	rvExtractRar(t, b, out)
	if got, _ := os.ReadFile(victim); !bytes.Equal(got, []byte("precious")) {
		t.Fatalf("file outside the output folder is now %q", got)
	}
}

// Bytes freed before a RAR entry DMS² can't extract make a plain-file
// fallback unsafe (download.folderFallback assumes nothing was freed), so an
// Unsupported error must not follow freed bytes.
func TestReview56RarLateUnsupportedAfterFree(t *testing.T) {
	lowerLarge(t, 1<<10, 16<<10)
	big := bytes.Repeat([]byte("0123456789abcdef"), 16<<10) // 256 KiB
	late := "late" + PartSuffix
	b := rar5Bytes(rarFile{name: "big.bin", data: big}, rarFile{name: late, data: []byte("x")})
	d := newDownload(t, b)
	size := int64(len(b))
	d.arrive(0, HeadLen)
	a, err := Read(d.f, size)
	if err != nil {
		t.Fatal(err)
	}
	x := extractor(t, a, d.f, t.TempDir())
	defer x.Close()
	var freed []Range
	for off := int64(HeadLen); off <= size+(16<<10); off += 8 << 10 {
		if off < size {
			d.arrive(off, min(off+8<<10, size))
		}
		for {
			r, err := x.Extract(context.Background(), d.missing)
			freed = append(freed, r.Freed...)
			var u *Unsupported
			if errors.As(err, &u) {
				if n := sumRanges(merge(freed)); n > 0 {
					t.Fatalf("Unsupported (%v) returned after %d bytes were freed", u, n)
				}
				return
			}
			if err != nil {
				if len(freed) > 0 && strings.Contains(err.Error(), late) {
					return
				}
				t.Fatalf("unexpected extraction error: %v", err)
			}
			if !r.More {
				break
			}
		}
	}
	t.Fatal("never reached the late output-name error")
}
