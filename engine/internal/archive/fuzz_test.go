package archive

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

const (
	fuzzTime  = time.Second
	fuzzAlloc = 256 << 20
)

// bounded runs f, a parser on hostile bytes, and fails if it takes longer
// than fuzzTime or allocates more than fuzzAlloc (a panic fails by itself).
func bounded(t *testing.T, f func()) {
	t.Helper()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	start := time.Now()
	f()
	took := time.Since(start)
	runtime.ReadMemStats(&after)
	if took > fuzzTime {
		t.Fatalf("took %v", took)
	}
	if n := after.TotalAlloc - before.TotalAlloc; n > fuzzAlloc {
		t.Fatalf("allocated %d MiB", n>>20)
	}
}

// seedFile is a file of testdata, for a fuzz seed.
func seedFile(f *testing.F, name string) []byte {
	f.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		f.Fatal(err)
	}
	return b
}

// seedZip is a small valid ZIP written by Go's writer, for a fuzz seed.
func seedZip() []byte {
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, n := range []string{"a.txt", "d/b.txt"} {
		fw, _ := w.Create(n)
		fw.Write(bytes.Repeat([]byte("hello "), 50))
	}
	w.SetComment("comment")
	w.Close()
	return buf.Bytes()
}

// addCuts adds b and the pieces of it a download cut short would hold: its
// front and its tail, at a few sizes.
func addCuts(f *testing.F, b []byte) {
	f.Add(b)
	for _, cut := range []int{len(b) / 2, len(b) - 10, 22, 32} {
		if cut > 0 && cut < len(b) {
			f.Add(b[:cut])
			f.Add(b[cut:])
		}
	}
}
