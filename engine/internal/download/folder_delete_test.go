package download

import (
	"os"
	"path/filepath"
	"testing"
)

func folderWithOther(t *testing.T, status Status) (*Download, string, string) {
	t.Helper()
	dir := t.TempDir()
	out := filepath.Join(dir, "big")
	os.MkdirAll(filepath.Join(out, "sub"), 0o755)
	os.WriteFile(filepath.Join(out, "sub", "a.txt"), []byte("a"), 0o644)
	os.WriteFile(filepath.Join(out, "mine.txt"), []byte("user"), 0o644)
	os.WriteFile(filepath.Join(out, "notes.dms.part"), []byte("x"), 0o644) // not the extractor's: stays
	d := New(&testEnv{}, State{ID: "fd", Dir: dir, Filename: "big.zip", Status: status,
		Folder: &Folder{On: true, Into: dir, Out: out, Made: true, Written: []string{"sub", "sub/a.txt"}}})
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
