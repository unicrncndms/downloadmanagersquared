package torrent

import (
	"bytes"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anacrolix/torrent/storage"

	"downloadmanagersquared/engine/internal/download"
)

func rvSession(t *testing.T, cfg Config) *Session {
	t.Helper()
	s, err := NewSession(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

func rvBolt(t *testing.T) storage.PieceCompletion {
	t.Helper()
	pc, err := storage.NewBoltPieceCompletion(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	return pc
}

func rvRead(p string) []byte {
	b, _ := os.ReadFile(p)
	return b
}

// rvComplete is how many of the torrent's pieces the swarm client counts as
// complete, once a line carries it; -1 before. It reads the client rather than
// Summary, whose Done is cached from a poll.
func rvComplete(tor *Torrent) int {
	at := tor.main()
	if at == nil || at.Info() == nil {
		return -1
	}
	n := 0
	for i := range at.NumPieces() {
		if at.Piece(i).State().Complete {
			n++
		}
	}
	return n
}

func rvForever() float64 { return 100 } // seed ratio: keeps the torrent in the swarm once downloaded

func TestReview32MagnetWithoutHashRefused(t *testing.T) {
	s := rvSession(t, Config{})
	tor, err := s.Add(State{ID: "bad", Magnet: download.Secret("magnet:?dn=x"), Dir: t.TempDir()})
	if err == nil {
		t.Fatalf("Add accepted a magnet with no info hash (hash %q)", tor.InfoHash())
	}
}

// Pausing during the recovery check must not make the next run trust the
// pieces the cancelled check never reached.
func TestReview43PausedRecoveryCheckRestarts(t *testing.T) {
	sw := newSwarm(t, 0, 64<<20)
	s := rvSession(t, Config{Completion: rvBolt(t), Unclean: true, Ratio: rvForever})
	dir := t.TempDir()
	bad := bytes.Clone(sw.data)
	bad[len(bad)-1] ^= 0xff // damage in the last piece
	os.WriteFile(filepath.Join(dir, sw.info.Name), bad, 0o644)
	tor, err := s.Add(State{ID: "t1", Magnet: sw.magnet(), Info: sw.infoBytes(t), Dir: dir, Status: download.StatusQueued})
	if err != nil {
		t.Fatal(err)
	}
	tor.Start()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(time.Millisecond) { // the check is quick: look often
		if at := tor.main(); at != nil && at.Info() != nil && checking(at) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for the check to start; status", tor.Status())
		}
	}
	if tor.verified.Load() {
		t.Fatal("verified before the check ended")
	}
	tor.Stop(download.StatusPaused)
	tor.Resume()
	tor.Start()
	defer tor.Stop(download.StatusPaused)
	last := sw.info.NumPieces() - 1
	waitFor(t, "the damaged last piece to be found", 20*time.Second, func() bool {
		at := tor.main()
		return at != nil && at.Info() != nil && !at.Piece(last).State().Complete
	})
}

// The torrent finishes only once its last piece passed its hash, not when its
// bytes are all in.
func TestReview30FinishWaitsForTheLastHash(t *testing.T) {
	t.Parallel()
	sw := newSwarm(t, 1, 1<<20)
	var peers atomic.Int32
	s := rvSession(t, Config{Ratio: rvForever})
	s.SetIfaces([]Iface{sw.iface("eth", &peers)})
	tor, err := s.Add(State{ID: "t1", Magnet: sw.magnet(), Info: sw.infoBytes(t), Dir: t.TempDir(), Status: download.StatusQueued})
	if err != nil {
		t.Fatal(err)
	}
	n := sw.info.NumPieces()
	var mu sync.Mutex
	reads := map[int]int{}
	release := make(chan struct{})
	var once sync.Once
	free := func() { once.Do(func() { close(release) }) }
	var held atomic.Bool
	tor.hashHook = func(i int) { // holds the hash of whichever piece comes in last
		mu.Lock()
		reads[i]++ // the first read is the start-up check of the empty file
		in := 0
		for _, r := range reads {
			if r >= 2 {
				in++
			}
		}
		last := reads[i] == 2 && in == n
		mu.Unlock()
		if last {
			held.Store(true)
			<-release
		}
	}
	tor.Start()
	defer tor.Stop(download.StatusPaused)
	defer free()
	waitFor(t, "the last piece's hash", 30*time.Second, held.Load)
	waitFor(t, "every byte in", 30*time.Second, func() bool { return tor.main().BytesCompleted() == int64(len(sw.data)) })
	time.Sleep(time.Second) // a poll or two
	if st := tor.State(); st.Status == StatusSeeding || !st.Finished.IsZero() {
		t.Fatalf("finished (%s) with the last piece's hash still to come", st.Status)
	}
	free()
	waitFor(t, "the torrent to seed", 30*time.Second, func() bool { return tor.Status() == StatusSeeding })
}

// A file ticked just as the old choice finished is fetched before the torrent
// counts as finished.
func TestReview36FileTickedAsItFinishesIsFetched(t *testing.T) {
	t.Parallel()
	sw := newMultiSwarm(t, 1, 256<<10, 256<<10)
	var peers atomic.Int32
	s := rvSession(t, Config{Ratio: rvForever})
	s.SetIfaces([]Iface{sw.iface("eth", &peers)})
	dir := t.TempDir()
	tor, err := s.Add(State{ID: "t1", Magnet: sw.magnet(), Info: sw.infoBytes(t), Dir: dir, Name: "pack", Skip: []int{1}, Status: download.StatusQueued})
	if err != nil {
		t.Fatal(err)
	}
	var ticked atomic.Bool
	tor.afterWalk = func() {
		tor.mu.Lock()
		in := tor.allIn
		tor.mu.Unlock()
		if in && !ticked.Load() {
			ticked.Store(true)
			if err := tor.SetFiles([]bool{true, true}); err != nil {
				t.Error(err)
			}
		}
	}
	tor.Start()
	defer tor.Stop(download.StatusPaused)
	waitFor(t, "the torrent to seed", 30*time.Second, func() bool { return tor.Status() == StatusSeeding })
	if !ticked.Load() {
		t.Fatal("the hook never ran")
	}
	waitFor(t, "the file ticked late", 10*time.Second, func() bool {
		fi, err := os.Stat(filepath.Join(dir, "pack", "f1.bin"))
		return err == nil && fi.Size() == 256<<10
	})
}
