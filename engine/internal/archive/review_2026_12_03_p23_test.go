package archive

import (
	"context"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Review 06: a folder Entry's time is restored for a later pass that writes
// into the same folder under other case.
func TestReview06ZipFolderTimeCase(t *testing.T) {
	t.Parallel()
	dirWhen := time.Date(2020, 1, 2, 3, 4, 6, 0, time.UTC)
	data := goZip(t, "",
		goFile{name: "Root/"},
		goFile{name: "Root/Photos/", modified: dirWhen},
		goFile{name: "Root/photos/image.jpg", data: []byte("jpg")},
	)
	d := newDownload(t, data)
	a := d.tail()
	if len(a.Entries) != 3 {
		t.Fatalf("%d entries", len(a.Entries))
	}
	out := t.TempDir()
	x := extractor(t, a, d.f, out)
	d.arrive(a.Entries[0].Start, a.Entries[1].End)
	extract(t, x, d.missing)
	d.arrive(a.Entries[2].Start, a.Entries[2].End)
	if r := extract(t, x, d.missing); len(r.Done) != 1 {
		t.Fatalf("done %v", r.Done)
	}
	fi, err := os.Stat(filepath.Join(out, "Photos"))
	if err != nil {
		t.Fatal(err)
	}
	if !fi.ModTime().Equal(dirWhen) {
		t.Fatalf("Photos modified %v, want %v", fi.ModTime().UTC(), dirWhen)
	}
}

// rwEncRar is a RAR5 whose first file is clear and whose second is encrypted
// (a file encryption record, no password check), with clear headers.
func rwEncRar() []byte {
	file := func(name string, data []byte, enc bool) []byte {
		var extra []byte
		if enc {
			rec := append(rarV(1), 0, 0, 0) // type, version 0, flags 0, kdf count 0
			rec = append(rec, make([]byte, 32)...)
			extra = append(rarV(uint64(len(rec))), rec...)
		}
		hflags := uint64(0x02)
		if enc {
			hflags |= 0x01
		}
		b := append(rarV(2), rarV(hflags)...)
		if enc {
			b = append(b, rarV(uint64(len(extra)))...)
		}
		b = append(b, rarV(uint64(len(data)))...)
		b = append(b, rarV(0x04)...)
		b = append(b, rarV(uint64(len(data)))...)
		b = append(b, rarV(0)...)
		b = binary.LittleEndian.AppendUint32(b, crc32.ChecksumIEEE(data))
		b = append(b, rarV(0)...)
		b = append(b, rarV(1)...)
		b = append(b, rarV(uint64(len(name)))...)
		b = append(b, name...)
		b = append(b, extra...)
		return append(rarBlock(b), data...)
	}
	out := []byte("Rar!\x1a\x07\x01\x00")
	out = append(out, rarBlock([]byte{1, 0, 0})...)
	out = append(out, file("a.txt", []byte("clear"), false)...)
	out = append(out, file("b.txt", make([]byte, 16), true)...)
	return append(out, rarBlock([]byte{5, 0, 0})...)
}

// Review 50: a password given up front is kept for a later encrypted file.
func TestReview50RarLaterFilePassword(t *testing.T) {
	t.Parallel()
	data := rwEncRar()
	d := newDownload(t, data)
	d.arrive(0, int64(len(data)))
	a, err := ReadWith(d.f, int64(len(data)), "secret")
	if err != nil {
		t.Fatalf("ReadWith: %v", err)
	}
	x := extractor(t, a, d.f, t.TempDir())
	defer x.Close()
	for {
		r, err := x.Extract(context.Background(), d.missing)
		if errors.Is(err, ErrPassword) {
			t.Fatalf("the password given to ReadWith was dropped: %v", err)
		}
		if err != nil || !r.More {
			return
		}
	}
}

// Review 52: a comment that holds something shaped like an end record.
func TestReview52SplitZipCommentPartCount(t *testing.T) {
	t.Parallel()
	end := func(disk uint16, comment []byte) []byte {
		b := binary.LittleEndian.AppendUint32(nil, sigEnd)
		b = binary.LittleEndian.AppendUint16(b, disk) // this disk
		b = binary.LittleEndian.AppendUint16(b, disk) // directory disk
		b = append(b, make([]byte, 4)...)             // entries
		b = append(b, make([]byte, 8)...)             // size, offset
		b = binary.LittleEndian.AppendUint16(b, uint16(len(comment)))
		return append(b, comment...)
	}
	tail := append([]byte("some central directory bytes"), end(2, end(9, nil))...)
	if n, err := ZipParts(tail); err != nil || n != 3 {
		t.Fatalf("ZipParts = %d, %v; want 3 parts", n, err)
	}
}

// Review 53: a 250-character name fits NTFS; extraction must not fail on the
// temporary name.
func TestReview53ArchiveTempNameLength(t *testing.T) {
	t.Parallel()
	name := strings.Repeat("a", 246) + ".txt"
	data := goZip(t, "", goFile{name: "Root/"}, goFile{name: "Root/" + name, data: []byte("hi")})
	d := newDownload(t, data)
	a := d.tail()
	d.arrive(0, a.DirStart)
	x := extractor(t, a, d.f, t.TempDir())
	defer x.Close()
	r, err := x.Extract(context.Background(), d.missing)
	if err != nil || len(r.Failed) > 0 || len(r.Done) != len(a.Entries) {
		t.Fatalf("done %d of %d, failed %v, err %v", len(r.Done), len(a.Entries), r.Failed, err)
	}
}
