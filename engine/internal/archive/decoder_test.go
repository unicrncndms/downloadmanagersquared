package archive

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

type panicAtPayload struct {
	File
	at int64
}

func (f panicAtPayload) ReadAt(buf []byte, off int64) (int, error) {
	if off == f.at {
		panic("private archive data")
	}
	return f.File.ReadAt(buf, off)
}

func TestDecoderPanicDiscardsUnfinishedEntry(t *testing.T) {
	data := goZip(t, "", goFile{name: "entry.txt", data: []byte("valid deflate payload")})
	d := newDownload(t, data)
	a := d.tail()
	d.arrive(0, a.DirStart)
	e := a.Entries[0]
	if e.Method != Deflate {
		t.Fatalf("fixture method is %d, want Deflate", e.Method)
	}
	out := t.TempDir()
	x := extractor(t, a, d.f, out)
	defer x.Close()
	payload, bad, err := x.header(e)
	if bad != "" || err != nil {
		t.Fatalf("read fixture header: %q, %v", bad, err)
	}

	src := x.f
	x.f = panicAtPayload{File: src, at: payload}
	path := filepath.Join(out, e.Name)
	if bad, err := x.extractFile(t.Context(), 0, e, path); bad != "" || !errors.Is(err, errDecoderPanic) {
		t.Fatalf("extract with decoder fault: %q, %v", bad, err)
	}
	for _, name := range []string{path, path + PartSuffix} {
		if _, err := os.Stat(name); !os.IsNotExist(err) {
			t.Fatalf("entry left on disk: %s (%v)", name, err)
		}
	}

	// A separate extraction can still publish the same good fixture.
	good := extractor(t, a, d.f, t.TempDir())
	defer good.Close()
	goodPath := filepath.Join(good.dir, e.Name)
	if bad, err := good.extractFile(t.Context(), 0, e, goodPath); bad != "" || err != nil {
		t.Fatalf("unrelated extraction: %q, %v", bad, err)
	}
	good.fl.wait(0)
	if b, err := os.ReadFile(goodPath); err != nil || string(b) != "valid deflate payload" {
		t.Fatalf("unrelated extraction output: %q, %v", b, err)
	}
}
