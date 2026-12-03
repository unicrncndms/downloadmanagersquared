package download

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
)

// failSaveEnv fails its n-th Save and every one after.
type failSaveEnv struct {
	testEnv
	n, saves atomic.Int32
}

func (e *failSaveEnv) Save(*Download) error {
	if e.saves.Add(1) >= e.n.Load() {
		return errors.New("access denied")
	}
	return nil
}

func pausedWithPart(t *testing.T, env Env, from string) (*Download, string) {
	t.Helper()
	os.MkdirAll(from, 0o755)
	d := New(env, State{ID: "sv", URL: "http://127.0.0.1:1/x", Dir: from, Filename: "a.bin", Size: 4, Allocated: true, RangeOK: true, Status: StatusPaused})
	part := d.partPath()
	if err := os.WriteFile(part, []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	return d, part
}

// Ticket 81: a move whose state can't be saved leaves the partial where the
// state says it is, whether the save fails before or after the rename.
func TestSetDirThatCannotSaveKeepsThePartialWhereTheStateSaysIt(t *testing.T) {
	for _, failAt := range []int32{1, 2} { // before the rename, after it
		root := t.TempDir()
		from, to := filepath.Join(root, "a"), filepath.Join(root, "b")
		env := &failSaveEnv{}
		env.n.Store(failAt)
		d, part := pausedWithPart(t, env, from)
		if err := d.SetDir(to); err == nil {
			t.Fatalf("fail at %d: SetDir reported success", failAt)
		}
		if !exists(part) || d.State().Dir != from || len(names(t, to)) != 0 {
			t.Fatalf("fail at %d: partial exists %v, dir %q, in the new folder %v", failAt, exists(part), d.State().Dir, names(t, to))
		}
	}
}

// Ticket 81: a stop between the rename and the final save leaves the intent
// saved; the next run finds the partial at its new place.
func TestARunAdoptsAPartialRenamedBeforeItsStateWasSaved(t *testing.T) {
	root := t.TempDir()
	from, to := filepath.Join(root, "a"), filepath.Join(root, "b")
	d, part := pausedWithPart(t, &testEnv{}, from)
	os.MkdirAll(to, 0o755)
	moved := filepath.Join(to, filepath.Base(part))
	d.mu.Lock()
	d.st.RenamePart = moved // what the saved intent says
	d.mu.Unlock()
	if err := os.Rename(part, moved); err != nil {
		t.Fatal(err)
	}
	if err := d.relocate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if st := d.State(); st.Dir != to || st.RenamePart != "" || !exists(d.partPath()) {
		t.Fatalf("dir %q, rename plan %q", st.Dir, st.RenamePart)
	}
}

// A plan that owns nothing (the old path is still there) leaves whatever is at
// its path alone, at recovery and when the download is removed with its files.
func TestAMovePlanDoesNotOwnItsDestination(t *testing.T) {
	for _, discard := range []bool{false, true} {
		root := t.TempDir()
		from, to := filepath.Join(root, "a"), filepath.Join(root, "b")
		d, part := pausedWithPart(t, &testEnv{}, from)
		os.MkdirAll(to, 0o755)
		other := filepath.Join(to, filepath.Base(part))
		os.WriteFile(other, []byte("other"), 0o644)
		d.mu.Lock()
		d.st.RenamePart = other
		d.mu.Unlock()
		if discard {
			d.Discard(true)
		} else if err := d.relocate(context.Background()); err != nil {
			t.Fatal(err)
		}
		if mustRead(t, other) != "other" {
			t.Fatalf("discard=%v: the other file was touched", discard)
		}
		if discard == exists(part) {
			t.Fatalf("discard=%v: the partial at its old path exists: %v", discard, exists(part))
		}
	}
}

// A file that takes the planned name after the plan was saved is not replaced.
func TestSetDirAndRenameNeverReplaceAFileThatAppearedMeanwhile(t *testing.T) {
	root := t.TempDir()
	from, to := filepath.Join(root, "a"), filepath.Join(root, "b")
	d, _ := pausedWithPart(t, &testEnv{}, from)
	os.MkdirAll(to, 0o755)
	raceOnce(t, to, "a.bin"+partSuffix, "other")
	if err := d.SetDir(to); err != nil {
		t.Fatal(err)
	}
	if mustRead(t, filepath.Join(to, "a.bin"+partSuffix)) != "other" || mustRead(t, d.partPath()) != "data" || d.State().Filename == "a.bin" {
		t.Fatalf("moved to %q", d.partPath())
	}
	raceOnce(t, to, "c.bin"+partSuffix, "other2")
	if err := d.Rename("c.bin"); err != nil {
		t.Fatal(err)
	}
	if mustRead(t, filepath.Join(to, "c.bin"+partSuffix)) != "other2" || mustRead(t, d.partPath()) != "data" || d.State().Filename == "c.bin" {
		t.Fatalf("renamed to %q", d.partPath())
	}
}

// A retry after a restart cut a move short keeps the partial it finds at the
// new place, though the state still can't be saved.
func TestARetriedSetDirKeepsTheAdoptedPartialWhenSavingFails(t *testing.T) {
	root := t.TempDir()
	from, to := filepath.Join(root, "a"), filepath.Join(root, "b")
	env := &failSaveEnv{}
	env.n.Store(1)
	d, part := pausedWithPart(t, env, from)
	os.MkdirAll(to, 0o755)
	moved := filepath.Join(to, filepath.Base(part))
	os.Rename(part, moved)
	d.mu.Lock()
	d.st.RenamePart = moved
	d.mu.Unlock()
	d.SetDir(to)
	if mustRead(t, moved) != "data" {
		t.Fatal("the partial was lost")
	}
}

// A case-only rename in a case-sensitive folder must not replace a distinct file with the new case.
func TestCaseOnlyRenameDoesNotReplaceADistinctFile(t *testing.T) {
	dir := t.TempDir()
	if out, err := exec.Command("fsutil.exe", "file", "setCaseSensitiveInfo", dir, "enable").CombinedOutput(); err != nil {
		t.Skipf("no case-sensitive folder here: %v %s", err, out)
	}
	d, _ := pausedWithPart(t, &testEnv{}, dir)
	other := filepath.Join(dir, "A.bin"+partSuffix)
	os.WriteFile(other, []byte("other"), 0o644)
	if err := d.Rename("A.bin"); err != nil {
		t.Fatal(err)
	}
	if mustRead(t, other) != "other" || mustRead(t, d.partPath()) != "data" || d.State().Filename == "A.bin" {
		t.Fatalf("renamed to %q", d.partPath())
	}
	// Without a distinct file, only the case changes.
	d2, _ := pausedWithPart(t, &testEnv{}, t.TempDir())
	if err := d2.Rename("A.bin"); err != nil || d2.State().Filename != "A.bin" {
		t.Fatalf("%v %q", err, d2.State().Filename)
	}
}
