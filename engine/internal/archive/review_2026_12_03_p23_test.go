package archive

import (
	"os"
	"path/filepath"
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
