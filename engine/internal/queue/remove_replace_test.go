package queue

import (
	"sync"
	"testing"
	"time"

	"downloadmanagersquared/engine/internal/download"
)

// Ticket 75: a Replace of the row while a Remove waits for the start gate
// must not leave the replacement alive and outside the queue.
func TestRemoveDiscardsTheInstanceItTookOut(t *testing.T) {
	old := queued(true)
	q := newQueue(t, old)
	repl := &fake{id: old.id, status: download.StatusQueued, yields: true, mode: old.mode}
	q.startMu.Lock() // a Schedule start in flight
	var wg sync.WaitGroup
	var replErr error
	wg.Add(2)
	go func() { defer wg.Done(); q.RemoveMany([]string{old.id}, true) }()
	time.Sleep(100 * time.Millisecond) // Remove is at the gate
	go func() { defer wg.Done(); replErr = q.Replace(old, repl) }()
	time.Sleep(100 * time.Millisecond)
	q.startMu.Unlock()
	wg.Wait()
	if _, err := q.Get(old.id); err == nil {
		t.Fatal("the row is still in the queue")
	}
	if replErr == nil && !repl.deleted {
		t.Fatal("the replacement left the queue without being discarded")
	}
}

// A removal that wins the gate before ReplaceStart leaves the replacement
// unstarted; one that comes after discards the started instance.
func TestReplaceStartDoesNotStartAnEntryOfARemovedRow(t *testing.T) {
	old := queued(true)
	q := newQueue(t, old)
	repl := &fake{id: old.id, status: download.StatusQueued, yields: true, mode: old.mode}
	q.Remove(old.id, false)
	if err := q.ReplaceStart(old, repl); err == nil || repl.running {
		t.Fatalf("err %v, replacement running %v", err, repl.running)
	}
}
