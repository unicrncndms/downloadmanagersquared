package queue

import (
	"os"
	"runtime"
	"testing"
)

// Ticket 74: a state file that can't be deleted keeps the row and its files,
// and the failure is reported for that id; the other ids are removed.
func TestRemoveKeepsTheRowWhenItsStateCannotBeDeleted(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("only Windows refuses to delete an open file")
	}
	a, b := queued(false), queued(false)
	q := newQueue(t, a, b)
	q.Save()
	f, err := os.Open(q.statePath("downloads", a.id)) // no delete sharing
	if err != nil {
		t.Fatal(err)
	}
	gone, failed := q.RemoveMany([]string{a.id, b.id}, true)
	if len(gone) != 1 || gone[0] != b.id || failed[a.id] == nil {
		t.Fatalf("gone %v, failed %v", gone, failed)
	}
	if _, err := q.Get(a.id); err != nil || a.deleted {
		t.Fatalf("row kept: %v, files discarded: %v", err == nil, a.deleted)
	}
	if err := q.Remove(a.id, true); err == nil {
		t.Fatal("Remove reported success")
	}
	f.Close()
	if err := q.Remove(a.id, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(q.statePath("downloads", a.id)); err == nil {
		t.Fatal("state file left")
	}
}
