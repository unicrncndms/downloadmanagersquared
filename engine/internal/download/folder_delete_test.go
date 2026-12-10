package download

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// proofOf is the proof of the named files in out, as the extraction records it.
func proofOf(t *testing.T, out string, names ...string) map[string]FileSig {
	t.Helper()
	m := map[string]FileSig{}
	for _, n := range names {
		fi, err := os.Lstat(filepath.Join(out, filepath.FromSlash(n)))
		if err != nil {
			t.Fatal(err)
		}
		m[n] = sigOf(fi)
	}
	return m
}

func folderWithOther(t *testing.T, status Status) (*Download, string, string) {
	t.Helper()
	dir := t.TempDir()
	out := filepath.Join(dir, "big")
	os.MkdirAll(filepath.Join(out, "sub"), 0o755)
	os.WriteFile(filepath.Join(out, "sub", "a.txt"), []byte("a"), 0o644)
	os.WriteFile(filepath.Join(out, "mine.txt"), []byte("user"), 0o644)
	os.WriteFile(filepath.Join(out, "notes.dms.part"), []byte("x"), 0o644) // not the extractor's: stays
	d := New(&testEnv{}, State{ID: "fd", Dir: dir, Filename: "big.zip", Status: status,
		Folder: &Folder{On: true, Into: dir, Out: out, Made: true, Written: []string{"sub", "sub/a.txt"}, Proof: proofOf(t, out, "sub/a.txt")}})
	return d, dir, out
}

// Ticket 79: a file the user added to the output folder survives removing the
// unfinished download with its files.
func TestDiscardKeepsOtherFilesInTheOutputFolder(t *testing.T) {
	t.Parallel()
	d, _, out := folderWithOther(t, StatusPaused)
	d.Discard(true)
	if got := names(t, out); len(got) != 2 || got[0] != "mine.txt" || got[1] != "notes.dms.part" {
		t.Fatalf("left in the folder: %v, want only the others' files", got)
	}
}

// The finished "Delete file" removes what was extracted, not the folder.
func TestDeleteFilesOfAFinishedFolderKeepsOtherFiles(t *testing.T) {
	t.Parallel()
	d, dir, out := folderWithOther(t, StatusCompleted)
	if err := d.DeleteFiles(os.Remove); err != nil {
		t.Fatal(err)
	}
	if got := names(t, out); len(got) != 2 {
		t.Fatalf("left in the folder: %v", got)
	}
	// With nothing else in it, the folder goes too.
	os.Remove(filepath.Join(out, "mine.txt"))
	os.Remove(filepath.Join(out, "notes.dms.part"))
	d.DeleteFiles(os.Remove)
	if got := names(t, dir); len(got) != 0 {
		t.Fatalf("left: %v", got)
	}
}

// A listed file that changed since the engine finished it, or has no proof, is not deleted.
func TestDeleteFilesKeepsAListedFileThatNoLongerMatchesItsProof(t *testing.T) {
	t.Parallel()
	d, _, out := folderWithOther(t, StatusCompleted)
	os.WriteFile(filepath.Join(out, "sub", "a.txt"), []byte("the user's own, longer"), 0o644)
	d.mu.Lock()
	d.st.Folder.Written = append(d.st.Folder.Written, "mine.txt") // named, never proven
	d.mu.Unlock()
	if err := d.DeleteFiles(os.Remove); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"sub/a.txt", "mine.txt"} {
		if !exists(filepath.Join(out, filepath.FromSlash(f))) {
			t.Errorf("%s was deleted without a matching proof", f)
		}
	}
}

// A move to FAT or exFAT rounds times to 2 s: still the engine's file; 10 s off is not.
func TestAProofToleratesTwoSecondsOfTimeRounding(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), "f")
	os.WriteFile(p, []byte("x"), 0o644)
	fi, _ := os.Lstat(p)
	sig := sigOf(fi)
	for _, c := range []struct {
		off  time.Duration
		want bool
	}{{time.Second, true}, {-2 * time.Second, true}, {10 * time.Second, false}} {
		os.Chtimes(p, fi.ModTime().Add(c.off), fi.ModTime().Add(c.off))
		now, _ := os.Lstat(p)
		if got := sig.matches(now); got != c.want {
			t.Errorf("off by %v: matches = %v", c.off, got)
		}
	}
}
