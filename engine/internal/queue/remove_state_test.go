package queue

import (
	"os"
	"runtime"
	"testing"
	"time"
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

// A second Remove of a row whose removal waits is told so, not that it is gone.
func TestASecondRemoveOfARowInRemovalIsRefused(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("only Windows refuses to delete an open file")
	}
	a := queued(false)
	q := newQueue(t, a)
	q.Save()
	f, err := os.Open(q.statePath("downloads", a.id))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	q.saveMu.Lock() // the first removal waits here
	done := make(chan struct{})
	go func() { q.RemoveMany([]string{a.id}, true); close(done) }()
	for {
		q.mu.Lock()
		in := q.inRemoval(a.id)
		q.mu.Unlock()
		if in {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if err := q.Remove(a.id, true); err == nil {
		t.Fatal("the second Remove reported success")
	}
	q.saveMu.Unlock()
	<-done
	if _, err := q.Get(a.id); err != nil {
		t.Fatal("the row did not come back after its removal failed")
	}
}

// Once a removal has deleted the state, no checkpoint is told it saved.
func TestACheckpointAfterTheStateWasDeletedIsNotSaved(t *testing.T) {
	a := queued(false)
	q := newQueue(t, a)
	q.mu.Lock()
	q.removing = map[string]bool{a.id: true}
	q.mu.Unlock()
	if err := q.SaveNow(a.id); err == nil {
		t.Fatal("SaveNow reported success")
	}
	q.MarkDirty(a.id)
	q.Save()
	if _, err := os.Stat(q.statePath("downloads", a.id)); err == nil {
		t.Fatal("the state was written back")
	}
}

// A checkpoint for a row that has left the queue (its Discard not yet done) is not told it saved.
func TestACheckpointForARowOutOfTheQueueIsNotSaved(t *testing.T) {
	a := queued(false)
	q := newQueue(t, a)
	q.mu.Lock()
	delete(q.byID, a.id)
	q.mu.Unlock()
	if err := q.SaveNow(a.id); err == nil {
		t.Fatal("SaveNow reported success")
	}
}
