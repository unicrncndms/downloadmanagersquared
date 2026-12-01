package engine

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Removing a download deletes its state file, and with it the sealed login and cookie it held:
// nothing the engine saved for it stays in the data folder.
func TestRemovingADownloadDeletesItsStateFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	e, err := open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	id, err := e.Add(AddRequest{URL: "https://example.com/a.iso", Cookie: "sid=SECRETCOOKIE", Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	e.queue.Save()
	state := filepath.Join(dir, "downloads", id+".json")
	b, err := os.ReadFile(state)
	if err != nil {
		t.Fatalf("no state file after a save: %v", err)
	}
	if bytes.Contains(b, []byte("SECRETCOOKIE")) {
		t.Fatalf("the cookie is saved readable: %s", b)
	}
	if err := e.Remove(id, false); err != nil {
		t.Fatal(err)
	}
	e.queue.Save()
	if _, err := os.Stat(state); !os.IsNotExist(err) {
		t.Fatalf("the state file is still there after Remove: %v", err)
	}
	filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if b, _ := os.ReadFile(p); bytes.Contains(b, []byte(id)) && strings.HasSuffix(p, ".json") && filepath.Base(p) != "order.json" {
				t.Errorf("%s still names the removed download", p)
			}
		}
		return nil
	})
}

// A state whose file name is a wildcard, removed with its file: only that one name is touched, never the folder's others.
func TestAWildcardFilenameDeletesNothingBeyondItself(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	save := t.TempDir()
	for _, n := range []string{"a.txt", "b.txt", "*"} {
		// "*" is not a legal Windows file name: only the two real ones exist.
		if n != "*" {
			os.WriteFile(filepath.Join(save, n), []byte("mine"), 0o644)
		}
	}
	e, err := open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	e.Shutdown()
	js := `{"id":"w1","url":"https://example.com/a","dir":"` + strings.ReplaceAll(save, `\`, `\\`) + `","filename":"*","status":"completed"}`
	// The name is a wildcard but no path: it is taken as the engine's own file name (not a path), and a removal is a plain os.Remove.
	plantState(t, dir, "downloads", "w1", js)
	e, err = open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	if err := e.Remove("w1", true); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"a.txt", "b.txt"} {
		if _, err := os.Stat(filepath.Join(save, n)); err != nil {
			t.Errorf("%s was deleted: %v", n, err)
		}
	}
}

// A state loaded with Folder.Out pointing at a folder of the user's that already holds files, removed with
// deleteFile, leaves that folder alone: only what the engine made is deleted. Today Discard is RemoveAll(Out).
func TestRemovingAFolderDownloadLeavesAFolderItDidNotMake(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	save := filepath.Join(t.TempDir(), "save")
	mine := filepath.Join(save, "mine")
	os.MkdirAll(mine, 0o755)
	os.WriteFile(filepath.Join(mine, "a.txt"), []byte("mine"), 0o644)
	e, err := open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	e.Shutdown()
	q := func(p string) string { return strings.ReplaceAll(p, `\`, `\\`) }
	js := `{"id":"f1","url":"https://example.com/a.zip","dir":"` + q(save) + `","filename":"a.zip","status":"paused","folder":{"on":true,"into":"` + q(save) + `","out":"` + q(mine) + `"}}`
	plantState(t, dir, "downloads", "f1", js)
	e, err = open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	if err := e.Remove("f1", true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(mine, "a.txt")); err != nil {
		t.Errorf("the user's folder was deleted: %v", err)
	}
}

// A Recycle of a path that is a junction does not follow it: the target's files stay.
func TestRecyclingAJunctionDoesNotFollowIt(t *testing.T) {
	t.Parallel()
	t.Skip("manual: the Recycle Bin and the shell's handling of a junction are not run from a test; check on the VM (DMSTEST) with a junction to a folder of files")
}
