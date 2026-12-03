package queue

import (
	"encoding/json"
	"os"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"downloadmanagersquared/engine/internal/atomicfile"
)

// Ticket 77: two overlapping saves of the window markers: the older snapshot
// must not be written after the newer one.
func TestWindowMarkerSavesDoNotOverlap(t *testing.T) {
	q := newQueue(t)
	q.winPaused = map[string]bool{"a": true, "b": true, "c": true}
	entered, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	winWrite = func(path string, v any) error {
		if calls.Add(1) == 1 { // the first save stalls before its write
			close(entered)
			<-release
		}
		return atomicfile.WriteJSON(path, v)
	}
	t.Cleanup(func() { winWrite = atomicfile.WriteJSON })
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); q.unwinPause("a") }()
	<-entered
	go func() { defer wg.Done(); q.unwinPause("b") }()
	time.Sleep(100 * time.Millisecond)
	close(release)
	wg.Wait()
	b, err := os.ReadFile(q.windowPath())
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	json.Unmarshal(b, &ids)
	if !slices.Equal(ids, []string{"c"}) {
		t.Fatalf("window.json holds %v, want [c]", ids)
	}
}

// A marker file that can't be deleted now is deleted by a later Save.
func TestWindowMarkerDeletionIsRetried(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("only Windows refuses to delete an open file")
	}
	q := newQueue(t)
	q.winPaused = map[string]bool{"a": true}
	q.saveWinPaused()
	f, err := os.Open(q.windowPath())
	if err != nil {
		t.Fatal(err)
	}
	q.unwinPause("a") // the last marker: the file is to go, but is held open
	f.Close()
	q.Save()
	if _, err := os.Stat(q.windowPath()); err == nil {
		t.Fatal("window.json is still there")
	}
}
