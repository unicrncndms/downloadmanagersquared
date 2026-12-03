package download

import (
	"context"
	"errors"
	"os"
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
	d.st.MovePart = moved // what the saved intent says
	d.mu.Unlock()
	if err := os.Rename(part, moved); err != nil {
		t.Fatal(err)
	}
	if err := d.relocate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if st := d.State(); st.Dir != to || st.MovePart != "" || !exists(d.partPath()) {
		t.Fatalf("dir %q, move part %q", st.Dir, st.MovePart)
	}
}
