package download

import (
	"os"
	"path/filepath"
	"testing"
)

// raceOnce makes other programs create path (with data) the first time a
// name in dir is about to be claimed.
func raceOnce(t *testing.T, dir, base string, data string) {
	t.Helper()
	done := false
	claimRace = func(p string) {
		if done || filepath.Dir(p) != dir || filepath.Base(p) != base {
			return
		}
		done = true
		if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(func() { claimRace = nil })
}

func mustRead(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Ticket 80: a file that arrives after the name was picked is not truncated.
func TestNewPartNeverTruncatesAnotherFile(t *testing.T) {
	for _, rangeOK := range []bool{true, false} {
		dir := t.TempDir()
		raceOnce(t, dir, "a.bin"+partSuffix, "other")
		d := &Download{st: State{ID: "x", Dir: dir, Filename: "a.bin", Size: 10, RangeOK: rangeOK}}
		d.mu.Lock()
		err := d.openFileLocked()
		d.mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		d.file.Close()
		if got := mustRead(t, filepath.Join(dir, "a.bin"+partSuffix)); got != "other" {
			t.Fatalf("rangeOK=%v: the other file now holds %q", rangeOK, got)
		}
		if d.st.Filename == "a.bin" || !exists(d.partPath()) {
			t.Fatalf("rangeOK=%v: took name %q", rangeOK, d.st.Filename)
		}
	}
}

// A part this download owns is reopened, not renamed away.
func TestOwnedPartIsReused(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.bin"+partSuffix), []byte("12345"), 0o644); err != nil {
		t.Fatal(err)
	}
	d := &Download{st: State{ID: "x", Dir: dir, Filename: "a.bin", Size: 5, RangeOK: true, Allocated: true}}
	d.mu.Lock()
	err := d.openFileLocked()
	d.mu.Unlock()
	if err != nil || d.st.Filename != "a.bin" {
		t.Fatalf("err %v, name %q", err, d.st.Filename)
	}
	d.file.Close()
}
