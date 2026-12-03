package torrent

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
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
	tor, err := s.Add(State{ID: "t1", Magnet: sw.magnet(), Info: sw.infoBytes(t), Dir: dir, Owned: sw.owned(dir), Status: download.StatusQueued})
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

// A different file of the torrent's name and length, on a clean run with the
// kept completion database, must not count as downloaded.
func TestReview37SameSizeFileNotTrusted(t *testing.T) {
	t.Parallel()
	sw := newSwarm(t, 0, 1<<20)
	s := rvSession(t, Config{Completion: rvBolt(t), Ratio: rvForever})
	dir := t.TempDir()
	other := make([]byte, len(sw.data))
	rand.Read(other)
	os.WriteFile(filepath.Join(dir, sw.info.Name), other, 0o644)
	tor, err := s.Add(State{ID: "t1", Magnet: sw.magnet(), Info: sw.infoBytes(t), Dir: dir, Status: download.StatusQueued})
	if err != nil {
		t.Fatal(err)
	}
	tor.Start()
	defer tor.Stop(download.StatusPaused)
	waitFor(t, "a line to carry it", 10*time.Second, func() bool { return rvComplete(tor) >= 0 })
	time.Sleep(2 * time.Second) // a hash check, if one runs, is over long before
	if n := rvComplete(tor); n != 0 {
		t.Fatalf("%d of %d pieces of an unrelated file count as complete (status %s)", n, sw.info.NumPieces(), tor.Status())
	}
}

// A partial file with trailing bytes from an older, larger torrent must not be
// promoted whole. It is not the torrent's: it stays as it is, and the torrent
// downloads under another name (the default, Keep both), or is refused.
func TestReview44OversizedPartNotPromoted(t *testing.T) {
	t.Parallel()
	sw := newSwarm(t, 0, 1<<20)
	s := rvSession(t, Config{})
	dir := t.TempDir()
	junk := append(bytes.Clone(sw.data), bytes.Repeat([]byte{7}, 4096)...)
	part := filepath.Join(dir, sw.info.Name+".part")
	os.WriteFile(part, junk, 0o644)
	tor, err := s.Add(State{ID: "t1", Magnet: sw.magnet(), Info: sw.infoBytes(t), Dir: dir, Status: download.StatusQueued})
	if err != nil {
		t.Fatal(err)
	}
	tor.Start()
	defer tor.Stop(download.StatusPaused)
	final := filepath.Join(dir, sw.info.Name)
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if fi, err := os.Stat(final); err == nil {
			if fi.Size() != int64(len(sw.data)) {
				t.Fatalf("promoted file is %d bytes, torrent declares %d", fi.Size(), len(sw.data))
			}
			return
		}
		if tor.Status() == download.StatusFailed {
			return // refusing the conflicting path is fine too
		}
		if st := tor.State(); st.Root != "" && st.Status == download.StatusRunning {
			if !bytes.Equal(rvRead(part), junk) {
				t.Fatal("the .part that was not the torrent's changed")
			}
			return // kept both: the torrent went under another name
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("neither promoted nor refused:", tor.Summary().Status)
}

// A recovery check that rejects an unrelated file at the output path must leave
// that file where it is.
func TestReview45RecheckKeepsUnrelatedFile(t *testing.T) {
	t.Parallel()
	sw := newSwarm(t, 0, 1<<20)
	s := rvSession(t, Config{Completion: rvBolt(t), Unclean: true})
	dir := t.TempDir()
	other := make([]byte, len(sw.data))
	rand.Read(other)
	final := filepath.Join(dir, sw.info.Name)
	os.WriteFile(final, other, 0o644)
	tor, err := s.Add(State{ID: "t1", Magnet: sw.magnet(), Info: sw.infoBytes(t), Dir: dir, Status: download.StatusQueued})
	if err != nil {
		t.Fatal(err)
	}
	tor.Start()
	defer tor.Stop(download.StatusPaused)
	waitFor(t, "the check to end", 20*time.Second, func() bool { return tor.Status() == download.StatusRunning })
	time.Sleep(500 * time.Millisecond)
	if !bytes.Equal(rvRead(final), other) {
		t.Fatal("the unrelated file at the output path was moved or changed by the recovery check")
	}
}

func rvCheck() string { return ExistsCheck }

// Check and use it: a file already there with the torrent's data is hashed and
// seeded, nothing downloaded.
func TestCheckAndUseSeedsAGoodFile(t *testing.T) {
	t.Parallel()
	sw := newSwarm(t, 0, 1<<20) // no peers: nothing can be downloaded
	s := rvSession(t, Config{OnExists: rvCheck, Ratio: rvForever})
	dir := t.TempDir()
	final := filepath.Join(dir, sw.info.Name)
	os.WriteFile(final, sw.data, 0o644)
	tor, err := s.Add(State{ID: "t1", Magnet: sw.magnet(), Info: sw.infoBytes(t), Dir: dir, Status: download.StatusQueued})
	if err != nil {
		t.Fatal(err)
	}
	tor.Start()
	defer tor.Stop(download.StatusPaused)
	waitFor(t, "the checked file to seed", 10*time.Second, func() bool { return tor.Status() == StatusSeeding })
	st := tor.State()
	if len(st.Adopted) != 0 || len(st.Owned) != 1 || st.Owned[0] != final {
		t.Fatalf("owned %q, adopted %q; want the file owned and the adoption over", st.Owned, st.Adopted)
	}
	if !bytes.Equal(rvRead(final), sw.data) {
		t.Fatal("the checked file changed")
	}
}

// Check and use it: a file with a damaged piece stops the torrent, and the file
// is neither renamed to .part, written nor deleted.
func TestCheckAndUseLeavesADamagedFileAsItIs(t *testing.T) {
	t.Parallel()
	sw := newSwarm(t, 1, 1<<20) // a seeder: the damaged piece could be fetched again
	var peers atomic.Int32
	s := rvSession(t, Config{OnExists: rvCheck, Ratio: rvForever})
	s.SetIfaces([]Iface{sw.iface("eth", &peers)})
	dir := t.TempDir()
	final := filepath.Join(dir, sw.info.Name)
	bad := bytes.Clone(sw.data)
	bad[len(bad)/2] ^= 0xff
	os.WriteFile(final, bad, 0o644)
	tor, err := s.Add(State{ID: "t1", Magnet: sw.magnet(), Info: sw.infoBytes(t), Dir: dir, Status: download.StatusQueued})
	if err != nil {
		t.Fatal(err)
	}
	tor.Start()
	defer tor.Stop(download.StatusPaused)
	waitFor(t, "the check to refuse it", 10*time.Second, func() bool { return tor.Status() == download.StatusFailed })
	time.Sleep(300 * time.Millisecond)
	if !bytes.Equal(rvRead(final), bad) {
		t.Fatal("the damaged file was moved or changed")
	}
	if exists(final + ".part") {
		t.Fatal("a .part was made of it")
	}
	if st := tor.State(); slices.Contains(st.Owned, final) {
		t.Fatal("the refused file still counts as the torrent's:", st.Owned)
	}
	tor.Discard(true)
	if !bytes.Equal(rvRead(final), bad) {
		t.Fatal("deleting the torrent deleted the file it refused")
	}
}

// Check and use it: no piece of the file goes to a peer before the whole
// check passed, here never, as its last piece fails.
func TestCheckAndUseUploadsNothingBeforeTheCheckPasses(t *testing.T) {
	t.Parallel()
	sw := newSwarm(t, 0, 1<<20)
	leech := sw.leecher(t, "192.0.2.50:6881") // before the magnet, so it names the leecher
	var peers atomic.Int32
	s := rvSession(t, Config{OnExists: rvCheck, Ratio: rvForever})
	s.SetIfaces([]Iface{sw.iface("eth", &peers)})
	dir := t.TempDir()
	final := filepath.Join(dir, sw.info.Name)
	bad := bytes.Clone(sw.data)
	bad[len(bad)-1] ^= 0xff // damage in the last piece
	os.WriteFile(final, bad, 0o644)
	tor, err := s.Add(State{ID: "t1", Magnet: sw.magnet(), Info: sw.infoBytes(t), Dir: dir, Status: download.StatusQueued})
	if err != nil {
		t.Fatal(err)
	}
	last := sw.info.NumPieces() - 1
	tor.hashHook = func(i int) {
		if i == last {
			time.Sleep(3 * time.Second) // the earlier pieces passed: time for the leecher to ask for them
		}
	}
	tor.Start()
	defer tor.Stop(download.StatusPaused)
	waitFor(t, "the check to refuse it", 20*time.Second, func() bool { return tor.Status() == download.StatusFailed })
	if n := leech.BytesCompleted(); n != 0 { // without the hold, it got the pieces checked before the last
		t.Fatalf("the leecher got %d bytes of a file whose check failed", n)
	}
}

// Check and use it: once the whole check passed, the file goes to peers.
func TestCheckAndUseUploadsOnceTheCheckPassed(t *testing.T) {
	t.Parallel()
	sw := newSwarm(t, 0, 1<<20)
	leech := sw.leecher(t, "192.0.2.50:6881")
	var peers atomic.Int32
	s := rvSession(t, Config{OnExists: rvCheck, Ratio: rvForever})
	s.SetIfaces([]Iface{sw.iface("eth", &peers)})
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, sw.info.Name), sw.data, 0o644)
	tor, err := s.Add(State{ID: "t1", Magnet: sw.magnet(), Info: sw.infoBytes(t), Dir: dir, Status: download.StatusQueued})
	if err != nil {
		t.Fatal(err)
	}
	tor.Start()
	defer tor.Stop(download.StatusPaused)
	waitFor(t, "the leecher to get the file", 30*time.Second, func() bool { return leech.BytesCompleted() == int64(len(sw.data)) })
}

// A one-file torrent with no name is stored under its info hash: a file
// already at that path is not the torrent's, as at any other path.
func TestANamelessTorrentsFileFollowsTheSetting(t *testing.T) {
	t.Parallel()
	sw := newSwarm(t, 0, 1<<20)
	info := sw.info
	info.Name = metainfo.NoName
	ib, err := bencode.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	ih := metainfo.HashBytes(ib)
	s := rvSession(t, Config{Completion: rvBolt(t), Unclean: true, Ratio: rvForever})
	dir := t.TempDir()
	mine := make([]byte, len(sw.data))
	rand.Read(mine)
	at := filepath.Join(dir, ih.HexString())
	os.WriteFile(at, mine, 0o644)
	tor, err := s.Add(State{ID: "t1", Magnet: download.Secret(metainfo.Magnet{InfoHash: ih}.String()), Info: ib, Dir: dir, Status: download.StatusQueued})
	if err != nil {
		t.Fatal(err)
	}
	tor.Start()
	defer tor.Stop(download.StatusPaused)
	waitFor(t, "a line to carry it", 10*time.Second, func() bool { return rvComplete(tor) >= 0 })
	time.Sleep(2 * time.Second)
	if n := rvComplete(tor); n != 0 {
		t.Fatalf("%d pieces of the file already there count as the torrent's (status %s)", n, tor.Status())
	}
	if !bytes.Equal(rvRead(at), mine) || exists(at+".part") {
		t.Fatal("the file already there was moved or changed")
	}
}

// Keep both: the torrent downloads under a numbered name, the file there stays.
func TestKeepBothDownloadsUnderANumberedName(t *testing.T) {
	t.Parallel()
	sw := newSwarm(t, 1, 1<<20)
	var peers atomic.Int32
	s := rvSession(t, Config{Ratio: rvForever})
	s.SetIfaces([]Iface{sw.iface("eth", &peers)})
	dir := t.TempDir()
	mine := filepath.Join(dir, sw.info.Name)
	os.WriteFile(mine, []byte("mine"), 0o644)
	tor, err := s.Add(State{ID: "t1", Magnet: sw.magnet(), Info: sw.infoBytes(t), Dir: dir, Status: download.StatusQueued})
	if err != nil {
		t.Fatal(err)
	}
	tor.Start()
	defer tor.Stop(download.StatusPaused)
	waitFor(t, "the torrent to seed", 30*time.Second, func() bool { return tor.Status() == StatusSeeding })
	numbered := filepath.Join(dir, "file (1).bin")
	waitFor(t, "the numbered file", 10*time.Second, func() bool { return bytes.Equal(rvRead(numbered), sw.data) })
	if string(rvRead(mine)) != "mine" {
		t.Fatal("the file already there changed")
	}
	if tor.Path() != numbered {
		t.Fatalf("path %q, want %q", tor.Path(), numbered)
	}
}

// Ask: the torrent waits paused until the answer, then does what it says.
func TestAskWaitsForTheAnswer(t *testing.T) {
	t.Parallel()
	sw := newSwarm(t, 0, 1<<20)
	asked := make(chan bool, 1)
	s := rvSession(t, Config{OnExists: func() string { return ExistsOverwrite }, Ratio: rvForever,
		Ask: func(_ *Torrent, _ string, overwrite bool) { asked <- overwrite }})
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, sw.info.Name), sw.data, 0o644)
	tor, err := s.Add(State{ID: "t1", Magnet: sw.magnet(), Info: sw.infoBytes(t), Dir: dir, Status: download.StatusQueued})
	if err != nil {
		t.Fatal(err)
	}
	tor.Start()
	defer tor.Stop(download.StatusPaused)
	select {
	case ow := <-asked:
		if !ow {
			t.Fatal("the overwrite setting asked without its warning")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("never asked")
	}
	if st := tor.State(); st.Status != download.StatusPaused || st.Error == "" || tor.Active() {
		t.Fatalf("waiting for the answer as %s (%q), in the swarm %v", st.Status, st.Error, tor.Active())
	}
	if err := tor.AnswerExists(ExistsCheck); err != nil {
		t.Fatal(err)
	}
	tor.Start()
	waitFor(t, "the checked file to seed", 10*time.Second, func() bool { return tor.Status() == StatusSeeding })
}

// A torrent that never started opened none of its files: Discard must leave a
// file the user already had at the torrent's path.
func TestReview05DiscardKeepsUnadoptedFiles(t *testing.T) {
	t.Parallel()
	sw := newMultiSwarm(t, 0, 256<<10, 256<<10)
	s := rvSession(t, Config{})
	dir := t.TempDir()
	pack := filepath.Join(dir, "pack")
	os.MkdirAll(pack, 0o755)
	mine, skippedPart := filepath.Join(pack, "f0.bin"), filepath.Join(pack, "f1.bin.part")
	os.WriteFile(mine, []byte("mine"), 0o644)
	os.WriteFile(skippedPart, []byte("also mine"), 0o644)
	tor, err := s.Add(State{ID: "t1", Magnet: sw.magnet(), Info: sw.infoBytes(t), Dir: dir, Name: "pack", Skip: []int{1}})
	if err != nil {
		t.Fatal(err)
	}
	tor.Discard(true) // never started
	if string(rvRead(mine)) != "mine" {
		t.Error("Discard deleted a file the torrent never opened")
	}
	if string(rvRead(skippedPart)) != "also mine" {
		t.Error("Discard deleted the .part of a skipped file")
	}
}

// A state from a version that kept no record of its files, started once, owns
// its chosen files, not a skipped file the user had at its path.
func TestLegacyStateOwnsNoSkippedFileThatWasThere(t *testing.T) {
	t.Parallel()
	sw := newMultiSwarm(t, 0, 256<<10, 256<<10)
	s := rvSession(t, Config{})
	dir := t.TempDir()
	mine := filepath.Join(dir, "pack", "f1.bin")
	os.MkdirAll(filepath.Dir(mine), 0o755)
	os.WriteFile(mine, []byte("mine"), 0o644)
	b, _ := json.Marshal(State{ID: "t1", Magnet: sw.magnet(), Info: sw.infoBytes(t), Dir: dir, Name: "pack", Skip: []int{1}, Status: download.StatusQueued})
	var raw map[string]any
	json.Unmarshal(b, &raw)
	delete(raw, "owned") // as an older version saved it
	b, _ = json.Marshal(raw)
	var st State
	if err := json.Unmarshal(b, &st); err != nil || !st.legacy {
		t.Fatalf("read as legacy %v (%v)", st.legacy, err)
	}
	tor, err := s.Add(st)
	if err != nil {
		t.Fatal(err)
	}
	tor.Start()
	waitFor(t, "its files claimed", 10*time.Second, func() bool { return tor.Status() == download.StatusRunning })
	tor.Discard(true)
	if string(rvRead(mine)) != "mine" {
		t.Fatal("deleting the torrent deleted a skipped file the user had")
	}
}

// A state from an older version that never ran (not finished, no piece kept)
// does not own a file at a chosen path: the file follows the setting, and the
// recovery check never moves it to .part.
func TestLegacyStateThatNeverRanLeavesAFileThatWasThere(t *testing.T) {
	t.Parallel()
	sw := newSwarm(t, 0, 1<<20)
	s := rvSession(t, Config{Completion: rvBolt(t), Unclean: true})
	dir := t.TempDir()
	mine := make([]byte, len(sw.data))
	rand.Read(mine)
	final := filepath.Join(dir, sw.info.Name)
	os.WriteFile(final, mine, 0o644)
	b, _ := json.Marshal(State{ID: "t1", Magnet: sw.magnet(), Info: sw.infoBytes(t), Dir: dir, Status: download.StatusQueued})
	var raw map[string]any
	json.Unmarshal(b, &raw)
	delete(raw, "owned") // as an older version saved it
	b, _ = json.Marshal(raw)
	var st State
	if err := json.Unmarshal(b, &st); err != nil || !st.legacy {
		t.Fatalf("read as legacy %v (%v)", st.legacy, err)
	}
	tor, err := s.Add(st)
	if err != nil {
		t.Fatal(err)
	}
	tor.Start()
	defer tor.Stop(download.StatusPaused)
	waitFor(t, "the check to end", 20*time.Second, func() bool { return tor.Status() == download.StatusRunning })
	time.Sleep(300 * time.Millisecond)
	if !bytes.Equal(rvRead(final), mine) || exists(final+".part") {
		t.Fatal("the file that was there was moved or changed")
	}
	tor.Stop(download.StatusPaused)
	tor.Discard(true)
	if !bytes.Equal(rvRead(final), mine) {
		t.Fatal("deleting the torrent deleted the file that was there")
	}
}

// Check and use it on one file that shares its last piece with the torrent's
// own complete .part: the piece passes, and the .part becomes the file.
func TestCheckAndUsePromotesTheTorrentsPartInASharedPiece(t *testing.T) {
	t.Parallel()
	src := t.TempDir()
	os.MkdirAll(filepath.Join(src, "pack"), 0o755)
	f0, f1 := make([]byte, 300<<10), make([]byte, 100<<10) // f1 lies in piece 1 only, beside f0's end
	rand.Read(f0)
	rand.Read(f1)
	os.WriteFile(filepath.Join(src, "pack", "f0.bin"), f0, 0o644)
	os.WriteFile(filepath.Join(src, "pack", "f1.bin"), f1, 0o644)
	sw := newSwarmOf(t, 0, src, "pack", false)
	s := rvSession(t, Config{OnExists: rvCheck, Ratio: rvForever})
	dir := t.TempDir()
	a, b := filepath.Join(dir, "pack", "f0.bin"), filepath.Join(dir, "pack", "f1.bin")
	os.MkdirAll(filepath.Dir(a), 0o755)
	os.WriteFile(a, f0, 0o644)         // the user's: checked and used
	os.WriteFile(b+".part", f1, 0o644) // the torrent's, from an earlier run
	tor, err := s.Add(State{ID: "t1", Magnet: sw.magnet(), Info: sw.infoBytes(t), Dir: dir, Name: "pack", Owned: []string{b}, Status: download.StatusQueued})
	if err != nil {
		t.Fatal(err)
	}
	tor.Start()
	defer tor.Stop(download.StatusPaused)
	waitFor(t, "the torrent to seed", 10*time.Second, func() bool { return tor.Status() == StatusSeeding })
	waitFor(t, "its .part to become the file", 10*time.Second, func() bool { return bytes.Equal(rvRead(b), f1) })
	if !bytes.Equal(rvRead(a), f0) {
		t.Fatal("the checked file changed")
	}
}

// A state from an older version that never ran does not own a lone .part at
// a chosen path either: another program's .part follows the setting too.
func TestLegacyStateThatNeverRanLeavesALonePart(t *testing.T) {
	t.Parallel()
	sw := newSwarm(t, 0, 1<<20)
	s := rvSession(t, Config{Completion: rvBolt(t)})
	dir := t.TempDir()
	part := filepath.Join(dir, sw.info.Name+".part")
	mine := []byte("another program's download")
	os.WriteFile(part, mine, 0o644)
	b, _ := json.Marshal(State{ID: "t1", Magnet: sw.magnet(), Info: sw.infoBytes(t), Dir: dir, Status: download.StatusQueued})
	var raw map[string]any
	json.Unmarshal(b, &raw)
	delete(raw, "owned") // as an older version saved it
	b, _ = json.Marshal(raw)
	var st State
	if err := json.Unmarshal(b, &st); err != nil || !st.legacy {
		t.Fatalf("read as legacy %v (%v)", st.legacy, err)
	}
	tor, err := s.Add(st)
	if err != nil {
		t.Fatal(err)
	}
	tor.Start()
	waitFor(t, "the download to start", 20*time.Second, func() bool { return tor.Status() == download.StatusRunning })
	tor.Stop(download.StatusPaused)
	tor.Discard(true)
	if !bytes.Equal(rvRead(part), mine) {
		t.Fatal("the .part that was there was changed or deleted with the torrent")
	}
}

// Check and use it on one file of several, the other missing: the piece they
// share fails, so the file can't be used, and it is left as it is.
func TestCheckAndUseWithASharedPieceLeavesTheFile(t *testing.T) {
	t.Parallel()
	src := t.TempDir()
	os.MkdirAll(filepath.Join(src, "pack"), 0o755)
	f0 := make([]byte, 300<<10) // pieces are 256 KiB: the second spans both files
	rand.Read(f0)
	os.WriteFile(filepath.Join(src, "pack", "f0.bin"), f0, 0o644)
	os.WriteFile(filepath.Join(src, "pack", "f1.bin"), make([]byte, 300<<10), 0o644)
	sw := newSwarmOf(t, 0, src, "pack", false)
	s := rvSession(t, Config{OnExists: rvCheck})
	dir := t.TempDir()
	mine := filepath.Join(dir, "pack", "f0.bin")
	os.MkdirAll(filepath.Dir(mine), 0o755)
	os.WriteFile(mine, f0, 0o644)
	tor, err := s.Add(State{ID: "t1", Magnet: sw.magnet(), Info: sw.infoBytes(t), Dir: dir, Name: "pack", Status: download.StatusQueued})
	if err != nil {
		t.Fatal(err)
	}
	tor.Start()
	defer tor.Stop(download.StatusPaused)
	waitFor(t, "the check to refuse it", 10*time.Second, func() bool { return tor.Status() == download.StatusFailed })
	if e := tor.State().Error; !strings.Contains(e, "could not be checked whole") {
		t.Fatalf("error %q, want it to say the file could not be checked whole", e)
	}
	if !bytes.Equal(rvRead(mine), f0) || exists(mine+".part") {
		t.Fatal("the file was moved or changed")
	}
}

// Pausing while the deferred storage opens must not hang: the storage asks for
// the torrent's paths while it holds its own lock, which the pause waits for.
func TestPauseWhileTheStorageOpensDoesNotHang(t *testing.T) {
	t.Parallel()
	sw := newSwarm(t, 0, 1<<20)
	s, err := NewSession(Config{}) // closed only if nothing hung: a hung Close would hang the test binary
	if err != nil {
		t.Fatal(err)
	}
	tor, err := s.Add(State{ID: "t1", Magnet: sw.magnet(), Info: sw.infoBytes(t), Dir: t.TempDir(), Status: download.StatusQueued})
	if err != nil {
		t.Fatal(err)
	}
	opening := make(chan struct{})
	var once sync.Once
	tor.openHook = func() { // under the storage's lock, before the file storage asks for paths
		once.Do(func() {
			close(opening)
			for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
				if !tor.mu.TryLock() { // the pause holds the torrent's lock
					time.Sleep(50 * time.Millisecond)
					return
				}
				tor.mu.Unlock()
			}
		})
	}
	tor.Start()
	select {
	case <-opening:
	case <-time.After(10 * time.Second):
		t.Fatal("the storage never opened")
	}
	paused := make(chan struct{})
	go func() { tor.Stop(download.StatusPaused); close(paused) }()
	select {
	case <-paused:
	case <-time.After(10 * time.Second):
		t.Fatal("pausing while the storage opens hung")
	}
	time.Sleep(200 * time.Millisecond) // the storage's open, cut short, returns to run
	if st := tor.State(); st.Status != download.StatusPaused || st.Error != "" {
		t.Errorf("paused as %s (%q)", st.Status, st.Error)
	}
	s.Close()
}

// A file the torrent never wrote is not its own: a file put at a skipped
// file's path after the download is not deleted with the torrent's files.
func TestDeleteFilesKeepsAFileTheTorrentNeverWrote(t *testing.T) {
	t.Parallel()
	sw := newMultiSwarm(t, 1, 256<<10, 256<<10) // a piece each: no piece shared
	var peers atomic.Int32
	s := rvSession(t, Config{Ratio: rvForever})
	s.SetIfaces([]Iface{sw.iface("eth", &peers)})
	dir := t.TempDir()
	tor, err := s.Add(State{ID: "t1", Magnet: sw.magnet(), Info: sw.infoBytes(t), Dir: dir, Name: "pack", Skip: []int{1}, Status: download.StatusQueued})
	if err != nil {
		t.Fatal(err)
	}
	tor.Start()
	defer tor.Stop(download.StatusPaused)
	waitFor(t, "the torrent to seed", 30*time.Second, func() bool { return tor.Status() == StatusSeeding })
	mine := filepath.Join(dir, "pack", "f1.bin")
	os.WriteFile(mine, []byte("mine"), 0o644)
	if err := tor.DeleteFiles(os.Remove); err != nil {
		t.Fatal(err)
	}
	if string(rvRead(mine)) != "mine" {
		t.Fatal("deleting the torrent's files deleted a file it never wrote")
	}
}

// A block written into the chosen file's part of a piece it shares with a
// skipped file makes only the chosen file the torrent's: the skipped one got
// no byte, so a file put at its path is not deleted with the torrent's files.
func TestABlockWrittenToOneFileOfASharedPieceOwnsOnlyThatFile(t *testing.T) {
	t.Parallel()
	src := t.TempDir()
	os.MkdirAll(filepath.Join(src, "pack"), 0o755)
	os.WriteFile(filepath.Join(src, "pack", "f0.bin"), make([]byte, 272<<10), 0o644) // piece 1 is 16 KiB of f0, then f1
	os.WriteFile(filepath.Join(src, "pack", "f1.bin"), make([]byte, 240<<10), 0o644)
	sw := newSwarmOf(t, 0, src, "pack", false)
	s := rvSession(t, Config{})
	dir := t.TempDir()
	tor, err := s.Add(State{ID: "t1", Magnet: sw.magnet(), Info: sw.infoBytes(t), Dir: dir, Name: "pack", Skip: []int{1}, Status: download.StatusQueued})
	if err != nil {
		t.Fatal(err)
	}
	tor.Start()
	defer tor.Stop(download.StatusPaused)
	waitFor(t, "the download to start", 10*time.Second, func() bool { return tor.Status() == download.StatusRunning })
	tor.mu.Lock()
	st := tor.shared.open[sw.hash]
	tor.mu.Unlock()
	if _, err := st.impl.Piece(sw.info.Piece(1)).WriteAt(make([]byte, 16<<10), 0); err != nil { // the block in f0 only, as a peer's would be
		t.Fatal(err)
	}
	tor.Stop(download.StatusPaused)
	mine := filepath.Join(dir, "pack", "f1.bin")
	os.WriteFile(mine, []byte("mine"), 0o644)
	if err := tor.DeleteFiles(os.Remove); err != nil {
		t.Fatal(err)
	}
	if string(rvRead(mine)) != "mine" {
		t.Fatal("deleting the torrent's files deleted a file it wrote no byte of")
	}
	if exists(filepath.Join(dir, "pack", "f0.bin.part")) {
		t.Fatal("the file it wrote was kept")
	}
}

// A chosen file not written yet is not the torrent's either: one put at its
// path while the torrent was paused is not deleted with the torrent.
func TestAFileAtAPathNotWrittenYetIsNotTheTorrents(t *testing.T) {
	t.Parallel()
	sw := newSwarm(t, 0, 1<<20) // no peers: nothing is written
	s := rvSession(t, Config{})
	dir := t.TempDir()
	tor, err := s.Add(State{ID: "t1", Magnet: sw.magnet(), Info: sw.infoBytes(t), Dir: dir, Status: download.StatusQueued})
	if err != nil {
		t.Fatal(err)
	}
	tor.Start()
	waitFor(t, "the download to start", 10*time.Second, func() bool { return tor.Status() == download.StatusRunning })
	tor.Stop(download.StatusPaused)
	mine := filepath.Join(dir, sw.info.Name)
	os.WriteFile(mine, []byte("mine"), 0o644)
	tor.Discard(true)
	if string(rvRead(mine)) != "mine" {
		t.Fatal("deleting the torrent deleted a file put at a path it had not written")
	}
}

// A whole check that passes on a skipped file's .part the user had leaves it
// a .part: it is not the torrent's to promote.
func TestAWholeCheckDoesNotPromoteAPartThatIsNotTheTorrents(t *testing.T) {
	t.Parallel()
	src := t.TempDir()
	os.MkdirAll(filepath.Join(src, "pack"), 0o755)
	f1 := make([]byte, 256<<10) // a piece each: no piece shared
	rand.Read(f1)
	os.WriteFile(filepath.Join(src, "pack", "f0.bin"), make([]byte, 256<<10), 0o644)
	os.WriteFile(filepath.Join(src, "pack", "f1.bin"), f1, 0o644)
	sw := newSwarmOf(t, 0, src, "pack", false)
	s := rvSession(t, Config{Completion: rvBolt(t), Unclean: true}) // a whole check at the start
	dir := t.TempDir()
	part := filepath.Join(dir, "pack", "f1.bin.part")
	os.MkdirAll(filepath.Dir(part), 0o755)
	os.WriteFile(part, f1, 0o644)
	tor, err := s.Add(State{ID: "t1", Magnet: sw.magnet(), Info: sw.infoBytes(t), Dir: dir, Name: "pack", Skip: []int{1}, Status: download.StatusQueued})
	if err != nil {
		t.Fatal(err)
	}
	tor.Start()
	defer tor.Stop(download.StatusPaused)
	waitFor(t, "the check to end", 20*time.Second, func() bool { return tor.Status() == download.StatusRunning })
	time.Sleep(300 * time.Millisecond)
	if exists(filepath.Join(dir, "pack", "f1.bin")) || !bytes.Equal(rvRead(part), f1) {
		t.Fatal("the skipped file's .part was promoted or changed")
	}
}

// A storage that can't open fails the torrent, which leaves the swarm and its
// queue slot, rather than waiting on a line with nowhere to write.
func TestAStorageThatCantOpenFailsTheTorrent(t *testing.T) {
	t.Parallel()
	sw := newMultiSwarm(t, 0, 256<<10, 256<<10)
	s := rvSession(t, Config{})
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "pack"), []byte("mine"), 0o644) // a file where its folder goes
	tor, err := s.Add(State{ID: "t1", Magnet: sw.magnet(), Info: sw.infoBytes(t), Dir: dir, Name: "pack", Status: download.StatusQueued})
	if err != nil {
		t.Fatal(err)
	}
	tor.Start()
	defer tor.Stop(download.StatusPaused)
	waitFor(t, "the torrent to fail", 10*time.Second, func() bool { return tor.Status() == download.StatusFailed })
	if tor.Active() || tor.State().Error == "" {
		t.Fatalf("failed in the swarm %v, with error %q", tor.Active(), tor.State().Error)
	}
	if string(rvRead(filepath.Join(dir, "pack"))) != "mine" {
		t.Fatal("the file in the way changed")
	}
}

// Replace it replaces a file, never a folder at the file's path or its .part:
// the question named a file.
func TestReplaceLeavesAFolderAtTheTorrentsPath(t *testing.T) { // not parallel: it swaps recycle
	var recycled []string
	old := recycle
	recycle = func(p string) error { recycled = append(recycled, p); return os.RemoveAll(p) }
	t.Cleanup(func() { recycle = old })
	sw := newSwarm(t, 0, 1<<20)
	asked := make(chan struct{}, 1)
	s := rvSession(t, Config{OnExists: func() string { return ExistsAsk },
		Ask: func(*Torrent, string, bool) { asked <- struct{}{} }})
	dir := t.TempDir()
	inside := filepath.Join(dir, sw.info.Name+".part", "mine.txt")
	os.MkdirAll(filepath.Dir(inside), 0o755)
	os.WriteFile(inside, []byte("mine"), 0o644)
	tor, err := s.Add(State{ID: "t1", Magnet: sw.magnet(), Info: sw.infoBytes(t), Dir: dir, Status: download.StatusQueued})
	if err != nil {
		t.Fatal(err)
	}
	tor.Start()
	defer tor.Stop(download.StatusPaused)
	select {
	case <-asked:
	case <-time.After(10 * time.Second):
		t.Fatal("never asked")
	}
	if err := tor.AnswerExists(ExistsReplace); err != nil {
		t.Fatal(err)
	}
	tor.Start()
	waitFor(t, "the answer to be done", 10*time.Second, func() bool {
		st := tor.Status()
		return st == download.StatusFailed || st == download.StatusRunning
	})
	if string(rvRead(inside)) != "mine" || len(recycled) > 0 {
		t.Fatalf("a folder at the torrent's path went: recycled %q", recycled)
	}
}

// failingPiece writes n bytes of a block, then fails.
type failingPiece struct {
	storage.PieceImpl
	n int
}

func (p failingPiece) WriteAt(b []byte, off int64) (int, error) {
	return min(p.n, len(b)), errors.New("disk gone")
}

// A write that spans the end of one file and the start of the next but fails
// before the storage reaches the second claims only the first: a file later put
// at the second's path is not the torrent's (Codex review, shared.go:190).
func TestAShortWriteClaimsOnlyTheFilesItReached(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.bin"), filepath.Join(dir, "b.bin")
	info := &metainfo.Info{PieceLength: 32 << 10, Files: []metainfo.FileInfo{{Length: 24 << 10, Path: []string{"a.bin"}}, {Length: 24 << 10, Path: []string{"b.bin"}}}}
	w := newWrites(info, []string{a, b})
	st := &sharedTorrent{wrote: w}
	blk := make([]byte, 16<<10) // 16 KiB at 16 KiB: 8 KiB of a, then 8 KiB of b
	if _, err := (lockedPiece{failingPiece{n: 4 << 10}, st, 0, 32 << 10}).WriteAt(blk, 16<<10); err == nil {
		t.Fatal("the failed write reported no error")
	}
	if !w.file[0].Load() || w.file[1].Load() {
		t.Fatalf("a %v, b %v: want only a, the file the write reached", w.file[0].Load(), w.file[1].Load())
	}
	// A folder at b's .part (another program's) is not the storage's: a failed write keeps b unclaimed.
	os.MkdirAll(b+".part", 0o755)
	if _, err := (lockedPiece{failingPiece{n: 8 << 10}, st, 0, 32 << 10}).WriteAt(blk, 16<<10); err == nil {
		t.Fatal("the failed write reported no error")
	}
	if w.file[1].Load() {
		t.Fatal("a folder at the .part path made b the torrent's")
	}
	os.Remove(b + ".part")
	// Failing as it starts b, after the storage created b's .part: b is the torrent's.
	os.WriteFile(b+".part", nil, 0o644)
	if _, err := (lockedPiece{failingPiece{n: 8 << 10}, st, 0, 32 << 10}).WriteAt(blk, 16<<10); err == nil {
		t.Fatal("the failed write reported no error")
	}
	if !w.file[1].Load() {
		t.Fatal("the .part a failed write created was not counted as the torrent's")
	}
}
