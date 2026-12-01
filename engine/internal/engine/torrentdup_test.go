package engine

import "testing"

// The same torrent added twice (its magnet, then one with other trackers, or its
// .torrent) is one row: two would share the swarm's torrent, so pausing or
// removing one would stop the other, and removing it with its files would
// delete the other's data.
func TestTheSameTorrentAddedTwiceIsOneRow(t *testing.T) {
	t.Parallel()
	e, err := open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	e.settings.SaveDir = t.TempDir()
	a, err := e.Add(AddRequest{URL: testMagnet})
	if err != nil {
		t.Fatal(err)
	}
	b, err := e.Add(AddRequest{URL: testMagnet + "&tr=udp%3A%2F%2Ftracker.example%3A1337"})
	if err != nil {
		t.Fatal(err)
	}
	if a != b {
		t.Errorf("the second add made row %s beside %s", b, a)
	}
	if n := downloadCount(e); n != 1 {
		t.Errorf("%d rows, want 1", n)
	}
}
