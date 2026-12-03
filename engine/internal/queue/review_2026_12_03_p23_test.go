package queue

import (
	"testing"

	"downloadmanagersquared/engine/internal/download"
	"downloadmanagersquared/engine/internal/paths"
)

// TestReview15PauseAllClearsWindowMarker: Pause all while the window is closed
// must keep the row paused when the window opens, as Pause does.
func TestReview15PauseAllClearsWindowMarker(t *testing.T) {
	a := queued(false)
	q := newQueue(t, a)
	q.Schedule(1, lo)
	q.SetWindow(false)
	if a.status != download.StatusPaused {
		t.Fatalf("closing the window left a %v", a.status)
	}
	q.PauseAll()
	q.SetWindow(true)
	if a.status != download.StatusPaused || a.running {
		t.Fatalf("window opened after Pause all: status %v running %v; want paused", a.status, a.running)
	}
}

// TestReview21MoveDoesNotStartOutsideWindow: a queued entry dragged onto a
// Start now row must not run in a closed window.
func TestReview21MoveDoesNotStartOutsideWindow(t *testing.T) {
	a, b := queued(false), queued(false)
	q := newQueue(t, a, b)
	q.SetWindow(false)
	if err := q.StartNow(a.id); err != nil {
		t.Fatal(err)
	}
	q.Schedule(1, lo)
	if !a.running {
		t.Fatal("start now did not run a")
	}
	if err := q.Move(b.id, a.id); err != nil {
		t.Fatal(err)
	}
	q.Schedule(1, lo)
	if b.running {
		t.Fatal("b runs outside the closed window though never started by hand")
	}
}

// TestReview24RemoveDropsStartNowMarker: removing a Start now row must not
// leave its id in the queue's manual-start set.
func TestReview24RemoveDropsStartNowMarker(t *testing.T) {
	a := queued(false)
	q := newQueue(t, a)
	if err := q.StartNow(a.id); err != nil {
		t.Fatal(err)
	}
	q.Schedule(1, lo)
	if !a.running {
		t.Fatal("a did not start")
	}
	if err := q.Remove(a.id, false); err != nil {
		t.Fatal(err)
	}
	q.Schedule(1, lo)
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.now[a.id] {
		t.Fatalf("removed id still in now: %v", q.now)
	}
}

// rwReplacing swaps itself for repl during Schedule's pass, as a VPN mode
// change does, after Schedule took its snapshot.
type rwReplacing struct {
	*fake
	q    *Queue
	repl Entry
	done bool
}

func (r *rwReplacing) VPN() paths.Mode {
	if !r.done {
		r.done = true
		if err := r.q.Replace(r, r.repl); err != nil {
			panic(err)
		}
	}
	return r.fake.VPN()
}

// TestReview39ReplacedEntryIsNotStarted: an entry replaced during Schedule
// must not be started from the stale snapshot.
func TestReview39ReplacedEntryIsNotStarted(t *testing.T) {
	oldF := queued(true)
	newF := &fake{id: oldF.id, status: download.StatusPaused, yields: true, mode: oldF.mode, added: oldF.added}
	q := New(t.TempDir(), nil)
	q.Add(&rwReplacing{fake: oldF, q: q, repl: newF})
	q.Schedule(1, lo)
	if oldF.running {
		t.Fatal("the replaced (stale) entry was started")
	}
}
