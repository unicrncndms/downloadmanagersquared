package engine

import (
	"sync"
	"testing"
	"time"

	"downloadmanagersquared/engine/internal/paths"
)

// Two adds of one torrent at once, the first held between its scan and insert,
// must leave one row.
func TestConcurrentTorrentAddsMakeOneRow(t *testing.T) {
	e, err := open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	dir := t.TempDir()
	var once sync.Once
	held, release := make(chan struct{}), make(chan struct{})
	afterTorrentScan = func() {
		once.Do(func() { close(held); <-release })
	}
	defer func() { afterTorrentScan = nil }()

	ids := make([]string, 2)
	errs := make([]error, 2)
	var wg sync.WaitGroup
	add := func(i int) {
		defer wg.Done()
		ids[i], errs[i] = e.addTorrent(torrentState(testMagnet, paths.Off, dir), "off")
	}
	wg.Add(2)
	go add(0)
	<-held
	go add(1)
	time.Sleep(200 * time.Millisecond) // the second add reaches its scan, or waits for the first
	close(release)
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if ids[0] != ids[1] {
		t.Errorf("ids differ: %q vs %q", ids[0], ids[1])
	}
	if n := len(e.queue.List()); n != 1 {
		t.Errorf("%d rows for one torrent, want 1", n)
	}
}
