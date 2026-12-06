package queue

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"downloadmanagersquared/engine/internal/download"
	"downloadmanagersquared/engine/internal/paths"
)

// fake is a download or torrent as the queue sees it.
type fake struct {
	id       string
	status   download.Status
	running  bool
	yields   bool // a torrent
	rejoins  bool // seeding: runs without a slot
	retrying bool // every link waits to retry: runs without a slot
	mode     paths.Mode
	waitVPN  bool
	added    time.Time
	deleted  bool
}

func (f *fake) ID() string                           { return f.id }
func (f *fake) Status() download.Status              { return f.status }
func (f *fake) Running() bool                        { return f.running }
func (f *fake) Path() string                         { return "" }
func (f *fake) Active() bool                         { return false }
func (f *fake) DriveBack() bool                      { return false }
func (f *fake) DeleteFiles(func(string) error) error { return nil }
func (f *fake) Files() []download.FileSummary        { return nil }
func (f *fake) Log() []download.Event                { return nil }
func (f *fake) Browser() string                      { return "" }
func (f *fake) Group() string                        { return "" }
func (f *fake) InfoHash() string                     { return "" }
func (f *fake) RestartCost() (int64, string)         { return 0, "" }
func (f *fake) Summary() download.Summary            { return download.Summary{ID: f.id, Status: f.status} }
func (f *fake) VPN() paths.Mode                      { return f.mode }
func (f *fake) Yields() bool                         { return f.yields }
func (f *fake) Rejoins() bool                        { return f.rejoins && !f.running }
func (f *fake) Retrying() bool                       { return f.retrying }
func (f *fake) Added() time.Time                     { return f.added }
func (f *fake) WaitingForVPN() bool                  { return f.status == download.StatusPaused && f.waitVPN }
func (f *fake) Resume()                              { f.Stop(download.StatusQueued) }
func (f *fake) Discard(deleteFiles bool)             { f.Stop(download.StatusPaused); f.deleted = deleteFiles }

func (f *fake) Saved() (string, any) {
	kind := "downloads"
	if f.yields {
		kind = "torrents"
	}
	return kind, map[string]string{"id": f.id}
}

func (f *fake) Start() {
	f.running, f.status = true, download.StatusRunning
}

func (f *fake) Stop(as download.Status) {
	f.running, f.status, f.waitVPN = false, as, false
}

func (f *fake) PauseForVPN() {
	if f.running || f.status == download.StatusQueued {
		f.running, f.status, f.waitVPN = false, download.StatusPaused, true
	}
}

var n int

func queued(yields bool) *fake {
	n++
	return &fake{id: string(rune('a' + n)), status: download.StatusQueued, yields: yields, mode: paths.Off,
		added: time.Unix(int64(n), 0)}
}

func newQueue(t *testing.T, es ...*fake) *Queue {
	t.Helper()
	q := New(t.TempDir(), nil)
	for _, e := range es {
		q.Add(e)
	}
	return q
}

var lo = paths.Snapshot{Ifaces: []paths.Iface{{ID: "lo", Present: true, Enabled: true}}}

func TestHTTPStartsBeforeAnEarlierQueuedTorrent(t *testing.T) {
	tor, http := queued(true), queued(false)
	newQueue(t, tor, http).Schedule(1, lo)
	if !http.running || tor.running {
		t.Fatalf("http running %v, torrent running %v; want the HTTP download first", http.running, tor.running)
	}
}

func TestHTTPTakesTheSlotOfTheLatestDownloadingTorrent(t *testing.T) {
	first, second := queued(true), queued(true)
	q := newQueue(t, first, second)
	q.Schedule(2, lo)
	http := queued(false)
	q.Add(http)
	q.Schedule(2, lo)
	if !http.running || !first.running || second.running || second.status != download.StatusQueued {
		t.Fatalf("http %v, first torrent %v, second %v (%q); want the latest torrent back in the queue",
			http.running, first.running, second.running, second.status)
	}
}

func TestSlotLimitHolds(t *testing.T) {
	a, b := queued(false), queued(false)
	newQueue(t, a, b).Schedule(1, lo)
	if !a.running || b.running {
		t.Fatalf("running %v and %v with one slot; want the first added only", a.running, b.running)
	}
}

func TestRejoiningEntryStartsWithoutASlot(t *testing.T) {
	seed := queued(true)
	seed.status, seed.rejoins = "seeding", true
	http := queued(false)
	newQueue(t, seed, http).Schedule(1, lo)
	if !seed.running || !http.running {
		t.Fatalf("seeding %v, http %v; want both, seeding holds no slot", seed.running, http.running)
	}
}

func TestVPNOnlyWaitsForATunnelThenQueuesAgain(t *testing.T) {
	d := queued(false)
	d.mode = paths.VPNOnly
	q := newQueue(t, d)
	q.Schedule(1, lo)
	if d.running || !d.WaitingForVPN() {
		t.Fatalf("with no tunnel: running %v, waiting %v", d.running, d.WaitingForVPN())
	}
	up := paths.Snapshot{Ifaces: []paths.Iface{{ID: "lo", Present: true, Enabled: true, UpTunnels: []string{paths.Tunnel("lo")}}}}
	q.Schedule(1, up)
	if !d.running {
		t.Fatalf("a tunnel is up but the download is %q", d.status)
	}
}

func TestVPNOnlyExtrasDoNotStartTorrents(t *testing.T) {
	http, torrent := queued(false), queued(true)
	http.mode, torrent.mode = paths.VPNOnly, paths.VPNOnly
	q := newQueue(t, http, torrent)
	snap := paths.Snapshot{Ifaces: []paths.Iface{{ID: "lo", Present: true, Enabled: true,
		UpTunnels: []string{paths.TunnelSlot("lo", 2)}}}}
	q.Schedule(2, snap)
	if !http.running || torrent.running || !torrent.WaitingForVPN() {
		t.Fatalf("extra alone: HTTP running %v, torrent running %v, torrent waiting %v", http.running, torrent.running, torrent.WaitingForVPN())
	}
	snap.Ifaces[0].UpTunnels = append(snap.Ifaces[0].UpTunnels, paths.Tunnel("lo"))
	q.Schedule(2, snap)
	if !torrent.running {
		t.Fatal("the first tunnel should release the torrent's VPN wait")
	}
}

func TestAUserPausedDownloadStaysPaused(t *testing.T) {
	d := queued(false)
	q := newQueue(t, d)
	q.Pause(d.id)
	q.Schedule(1, lo)
	if d.running {
		t.Fatal("a paused download started")
	}
	q.Resume(d.id)
	q.Schedule(1, lo)
	if !d.running {
		t.Fatalf("a resumed download is %q", d.status)
	}
}

func TestChangesAreSavedByKindAndRemovedWithTheEntry(t *testing.T) {
	dir := t.TempDir()
	q := New(dir, nil)
	http, tor := queued(false), queued(true)
	q.Add(http)
	q.Add(tor)
	q.Save()
	for _, p := range []string{filepath.Join(dir, "downloads", http.id+".json"), filepath.Join(dir, "torrents", tor.id+".json")} {
		b, err := os.ReadFile(p)
		var st map[string]string
		if err != nil || json.Unmarshal(b, &st) != nil {
			t.Fatalf("%s not saved: %v", p, err)
		}
	}
	if err := q.Remove(tor.id, true); err != nil {
		t.Fatal(err)
	}
	if !tor.deleted || len(q.List()) != 1 {
		t.Fatalf("removed torrent: files deleted %v, %d left in the queue", tor.deleted, len(q.List()))
	}
	if _, err := os.Stat(filepath.Join(dir, "torrents", tor.id+".json")); !os.IsNotExist(err) {
		t.Fatal("a removed torrent's state is still on disk")
	}
}

// counting counts how often the queue asks for its state: each call clones the
// state and flushes the .part, so a save must ask once.
type counting struct {
	*fake
	saved int
}

func (c *counting) Saved() (string, any) { c.saved++; return c.fake.Saved() }

func TestASaveAsksTheEntryForItsStateOnce(t *testing.T) {
	q := New(t.TempDir(), nil)
	c := &counting{fake: queued(false)}
	q.Add(c)
	q.Save()
	if c.saved != 1 {
		t.Fatalf("Save called Saved %d times", c.saved)
	}
	if err := q.SaveNow(c.id); err != nil || c.saved != 2 {
		t.Fatalf("SaveNow: err %v, %d calls in all", err, c.saved)
	}
}

type private struct{ *fake }

func (private) Saved() (string, any) { return "", nil }

// A private-window download ("" kind) gets no state file from Save or SaveNow.
func TestAnEntryWithNoKindIsNotSaved(t *testing.T) {
	dir := t.TempDir()
	q := New(dir, nil)
	p := private{queued(false)}
	q.Add(p)
	q.Save()
	if err := q.SaveNow(p.id); err != nil {
		t.Fatal(err)
	}
	if files, _ := filepath.Glob(filepath.Join(dir, "*", "*.json")); len(files) != 0 {
		t.Fatalf("saved %v", files)
	}
}

func TestLoadedEntriesComeBackInTheOrderAdded(t *testing.T) {
	a, b, c := queued(false), queued(true), queued(false)
	q := New(t.TempDir(), []Entry{c, a, b})
	var got []string
	for _, e := range q.List() {
		got = append(got, e.ID())
	}
	if want := []string{a.id, b.id, c.id}; len(got) != 3 || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Fatalf("order %v, want %v", got, want)
	}
}

func TestLoweringTheLimitQueuesTheNewestRunning(t *testing.T) {
	a, b, c := queued(false), queued(false), queued(false)
	q := newQueue(t, a, b, c)
	q.Schedule(3, lo)
	if !a.running || !b.running || !c.running {
		t.Fatalf("all three should run at limit 3")
	}
	q.Schedule(1, lo)
	if !a.running || b.running || c.running || b.status != download.StatusQueued || c.status != download.StatusQueued {
		t.Fatalf("at limit 1 only the oldest runs; got a %v b %v/%s c %v/%s", a.running, b.running, b.status, c.running, c.status)
	}
	q.Schedule(1, lo)
	if !a.running || b.running || c.running {
		t.Fatal("the queued ones must stay queued at the same limit")
	}
}

func TestLoweringTheLimitQueuesATorrentBeforeAnHTTPDownload(t *testing.T) {
	h, tor := queued(false), queued(true)
	q := newQueue(t, h, tor)
	q.Schedule(2, lo)
	if !h.running || !tor.running {
		t.Fatalf("both should run at limit 2")
	}
	q.Schedule(1, lo)
	if !h.running || tor.running || tor.status != download.StatusQueued {
		t.Fatalf("the torrent gives up its slot first; got http %v torrent %v/%s", h.running, tor.running, tor.status)
	}
}

func TestAMovedEntryStartsFirstAndKeepsItsPlace(t *testing.T) {
	dir := t.TempDir()
	a, b, c := queued(false), queued(false), queued(false)
	q := New(dir, nil)
	for _, e := range []*fake{a, b, c} {
		q.Add(e)
	}
	if err := q.Move(c.id, a.id); err != nil {
		t.Fatal(err)
	}
	if err := q.Move(a.id, ""); err != nil {
		t.Fatal(err)
	}
	q.Schedule(1, lo)
	if !c.running || a.running || b.running {
		t.Fatalf("running a %v b %v c %v; want c, moved to the front", a.running, b.running, c.running)
	}
	// After a restart, with one added since the move: the moved order, then the new one.
	d := queued(false)
	var got []string
	for _, e := range New(dir, []Entry{d, a, b, c}).List() {
		got = append(got, e.ID())
	}
	if want := []string{c.id, b.id, a.id, d.id}; !slices.Equal(got, want) {
		t.Fatalf("order after restart %v, want %v", got, want)
	}
	if err := q.Move("nope", ""); err == nil {
		t.Fatal("moving an unknown download succeeded")
	}
}

func TestAQueuedEntryMovedBeforeARunningOneTakesItsSlot(t *testing.T) {
	a, b, c := queued(false), queued(false), queued(false)
	q := newQueue(t, a, b, c)
	q.Schedule(1, lo)
	if err := q.Move(c.id, a.id); err != nil {
		t.Fatal(err)
	}
	q.Schedule(1, lo)
	if !c.running || a.running || b.running || a.status != download.StatusQueued {
		t.Fatalf("running: a %v b %v c %v", a.running, b.running, c.running)
	}
	// A held entry (a split archive's part waiting its turn) takes no slot.
	q.Hold(map[string]bool{b.id: true})
	q.Move(b.id, c.id)
	if !c.running || b.running {
		t.Fatal("a held entry took a slot")
	}
}

func TestStartNowRunsBesideTheSlots(t *testing.T) {
	a, b := queued(false), queued(false)
	q := newQueue(t, a, b)
	q.Schedule(1, lo)
	if err := q.StartNow(b.id); err != nil {
		t.Fatal(err)
	}
	q.Schedule(1, lo)
	if !a.running || !b.running {
		t.Fatalf("a %v, b %v; want both running, the limit is 1", a.running, b.running)
	}
	if err := q.StartNow(b.id); err == nil {
		t.Fatal("a running download started now")
	}
}

func TestStartNowStillWaitsForATunnelUnderVPNOnly(t *testing.T) {
	a, b := queued(false), queued(false)
	b.mode = paths.VPNOnly
	q := newQueue(t, a, b)
	if err := q.StartNow(b.id); err != nil {
		t.Fatal(err)
	}
	q.Schedule(1, lo)
	if b.running {
		t.Fatal("started by hand without a tunnel under VPN only")
	}
	up := paths.Snapshot{Ifaces: []paths.Iface{{ID: "lo", Present: true, Enabled: true, UpTunnels: []string{paths.Tunnel("lo")}}}}
	q.Schedule(1, up)
	q.Schedule(1, up)
	if !a.running || !b.running {
		t.Fatalf("tunnel up: a %v, b %v; want both running beside the limit of 1", a.running, b.running)
	}
}

// removing is a seeding entry the user removes after Schedule's snapshot was
// taken, between its Rejoins check and its start.
type removing struct {
	*fake
	q *Queue
}

func (r *removing) Rejoins() bool {
	done := make(chan struct{})
	go func() { r.q.Remove(r.id, false); close(done) }()
	<-done
	return r.fake.Rejoins()
}

func TestAnEntryRemovedDuringScheduleIsNotStarted(t *testing.T) {
	seed := queued(true)
	seed.status, seed.rejoins = "seeding", true
	q := New(t.TempDir(), nil)
	q.Add(&removing{fake: seed, q: q})
	q.Schedule(1, lo)
	if seed.running {
		t.Fatal("a removed torrent was started by Schedule")
	}
}

func TestAFailedStateWriteIsTriedAgain(t *testing.T) {
	dir := t.TempDir()
	q := New(dir, nil)
	d := queued(false)
	q.Add(d)
	// A file where the state directory goes makes the first write fail.
	blocker := filepath.Join(dir, "downloads")
	if err := os.WriteFile(blocker, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	q.Save()
	if err := os.Remove(blocker); err != nil {
		t.Fatal(err)
	}
	q.Save()
	if _, err := os.Stat(filepath.Join(dir, "downloads", d.id+".json")); err != nil {
		t.Fatalf("state not saved after the write failed once: %v", err)
	}
}

// discarding lists the queue from inside Discard, as the engine's snapshot does
// while a running download's connections still close.
type discarding struct {
	*fake
	q    *Queue
	seen []Entry
}

func (d *discarding) Discard(deleteFiles bool) { d.seen = d.q.List(); d.fake.Discard(deleteFiles) }

func TestAnEntryBeingRemovedLeavesNoHoleInTheList(t *testing.T) {
	a, b := queued(false), queued(false)
	q := New(t.TempDir(), nil)
	d := &discarding{fake: b, q: q}
	q.Add(a)
	q.Add(d)
	if err := q.Remove(b.id, true); err != nil {
		t.Fatal(err)
	}
	for _, e := range d.seen {
		if e == nil {
			t.Fatal("List held a nil entry while Remove was discarding one")
		}
	}
}

// RemoveMany takes several in one pass and skips an id that is in no row.
func TestRemoveManyRemovesTheListedAndSkipsTheRest(t *testing.T) {
	a, b, c := queued(false), queued(false), queued(false)
	q := New(t.TempDir(), nil)
	q.Add(a)
	q.Add(b)
	q.Add(c)
	gone, _ := q.RemoveMany([]string{a.id, "nope", c.id}, false)
	if len(gone) != 2 {
		t.Fatalf("removed %v, want two", gone)
	}
	if l := q.List(); len(l) != 1 || l[0].ID() != b.id {
		t.Fatalf("list after removing a and c: %v", l)
	}
	if err := q.Remove(a.id, false); err == nil {
		t.Fatal("a removed entry can be removed again")
	}
}

func TestARetryingDownloadGivesItsSlotToTheNextUntilItFetchesAgain(t *testing.T) {
	stuck, next := queued(false), queued(false)
	q := newQueue(t, stuck, next)
	q.Schedule(1, lo)
	stuck.retrying = true
	q.Schedule(1, lo)
	if !stuck.running || !next.running {
		t.Fatalf("retrying %v, next %v; want both: the retrying one keeps trying without its slot", stuck.running, next.running)
	}
	stuck.retrying = false // a link is ready again: back over the limit
	q.Schedule(1, lo)
	if !stuck.running || next.running || next.status != download.StatusQueued {
		t.Fatalf("recovered %v, next %v/%s; want the newest back in the queue", stuck.running, next.running, next.status)
	}
}

func TestARetryingDownloadStartsNoMoreThanItsOwnSlotsWorth(t *testing.T) {
	stuck, b, c := queued(false), queued(false), queued(false)
	q := newQueue(t, stuck, b, c)
	q.Schedule(1, lo)
	stuck.retrying = true
	q.Schedule(1, lo)
	q.Schedule(1, lo)
	if !b.running || c.running {
		t.Fatalf("b %v, c %v; want one in the retrying download's slot only", b.running, c.running)
	}
}

// Order moves the entries it names among the places they hold, and leaves
// them be when they already are in order.
func TestOrderPutsEntriesInOrderAmongTheirPlaces(t *testing.T) {
	a, b, c, d := queued(false), queued(false), queued(false), queued(false)
	q := newQueue(t, a, b, c, d)
	q.Order([]string{a.id, b.id}) // already so
	q.Order([]string{d.id, b.id, "missing"})
	var got []string
	for _, e := range q.List() {
		got = append(got, e.ID())
	}
	if want := []string{a.id, d.id, c.id, b.id}; !slices.Equal(got, want) {
		t.Fatalf("order %v, want %v", got, want)
	}
}

// slowSave is an entry whose state takes a while to write.
type slowSave struct {
	*fake
	release chan struct{}
}

func (s slowSave) Saved() (string, any) { <-s.release; return s.fake.Saved() }

func TestSaveSoonDoesNotBlockAndRunsOnce(t *testing.T) {
	t.Parallel()
	q := New(t.TempDir(), nil)
	s := slowSave{&fake{id: "slow", status: download.StatusQueued}, make(chan struct{})}
	q.Add(s)
	start := time.Now()
	q.SaveSoon()
	q.SaveSoon() // the first is still running: this one does nothing
	if d := time.Since(start); d > time.Second {
		t.Fatalf("SaveSoon blocked for %v", d)
	}
	close(s.release)
	q.Save() // waits for the first, then has nothing left
	if _, err := os.Stat(q.statePath("downloads", "slow")); err != nil {
		t.Fatalf("state not written: %v", err)
	}
}

// seeder is a torrent seeding: in the swarm once started, with no slot.
type seeder struct {
	*fake
	active bool
}

func (s *seeder) Active() bool  { return s.active }
func (s *seeder) Rejoins() bool { return !s.active }
func (s *seeder) Start()        { s.active = true }

func TestScheduleCapsSeedsWithoutSlots(t *testing.T) {
	var seeds []*seeder
	var es []Entry
	for range MaxSlotless + 10 {
		s := &seeder{fake: queued(true)}
		seeds = append(seeds, s)
		es = append(es, s)
		s.added = time.Unix(int64(len(es)), 0)
	}
	q := New(t.TempDir(), es)
	q.Schedule(4, lo)
	q.Schedule(4, lo) // later ticks add nothing
	active := 0
	for _, s := range seeds {
		if s.active {
			active++
		}
	}
	if active != MaxSlotless {
		t.Fatalf("%d seeds in the swarm, want the cap %d", active, MaxSlotless)
	}
	seeds[0].active = false // one stops, and rejoins first in the order: still the cap, no more
	q.Schedule(4, lo)
	active = 0
	for _, s := range seeds {
		if s.active {
			active++
		}
	}
	if active != MaxSlotless {
		t.Fatalf("%d seeds in the swarm after one rejoined, want %d", active, MaxSlotless)
	}
}

func TestSetSlotlessCapLimitsSeeds(t *testing.T) {
	var es []Entry
	var seeds []*seeder
	for i := range 6 {
		s := &seeder{fake: queued(true)}
		s.added = time.Unix(int64(i), 0)
		seeds, es = append(seeds, s), append(es, s)
	}
	q := New(t.TempDir(), es)
	q.SetSlotlessCap(2)
	q.Schedule(4, lo)
	n := 0
	for _, s := range seeds {
		if s.active {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("%d seeds in the swarm, want the set cap 2", n)
	}
}
