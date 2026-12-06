// Package queue is the downloads list: HTTP downloads and torrents in the
// order added or moved, which of them hold the Max parallel slots, and their saved state.
package queue

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"downloadmanagersquared/engine/internal/atomicfile"
	"downloadmanagersquared/engine/internal/download"
	"downloadmanagersquared/engine/internal/paths"
)

// Entry is an HTTP download or a torrent as the queue sees it.
type Entry interface {
	ID() string
	Status() download.Status
	Running() bool // holds a slot, unless Retrying
	Active() bool  // is in the swarm, even without a slot
	Start()
	Stop(as download.Status)
	Path() string
	Summary() download.Summary
	Added() time.Time
	VPN() paths.Mode
	PauseForVPN()
	WaitingForVPN() bool
	DriveBack() bool

	// DeleteFiles removes only this entry's finished output with del.
	DeleteFiles(del func(string) error) error
	// Files is the list for choosing torrent files, nil if unavailable.
	Files() []download.FileSummary
	// Log is the activity log, nil for an entry that keeps none.
	Log() []download.Event
	Browser() string
	Group() string
	InfoHash() string
	RestartCost() (bytes int64, filename string)

	// Resume lets a stopped entry run again.
	Resume()
	// Discard stops the entry for good, deleting its files if asked and they
	// aren't finished yet.
	Discard(deleteFiles bool)
	// Yields: queues behind HTTP downloads and gives its slot to one.
	Yields() bool
	// Rejoins: should start now without taking a slot.
	Rejoins() bool
	// Retrying: running, but every link waits to retry. It keeps running
	// without a slot, so a link that can't be reached doesn't hold up the
	// queue; once it fetches again it holds one, and the newest give theirs back.
	Retrying() bool
	// Saved is the entry's kind, which names its state directory, and its state.
	// Kind "" is an entry kept in memory only: nothing is written for it.
	Saved() (kind string, state any)
}

// MaxSlotless is the default cap on the torrents in the swarm that hold no
// slot (seeding, or fetching metadata); more wait until one stops. Each is a
// library torrent per line with its own peers, so hundreds at once would swamp the process.
const MaxSlotless = 50

type Queue struct {
	dir string

	// saveMu orders the state files' writes: two Saves (the tick's and Close's)
	// never write one file at once, and a Remove never runs during a Save that
	// would write its file back.
	saveMu sync.Mutex
	saving atomic.Bool // a SaveSoon is running

	// startMu orders Schedule's starts against Remove taking an entry out of
	// byID: once Remove has, Schedule no longer starts that entry.
	startMu sync.Mutex

	mu        sync.Mutex
	byID      map[string]Entry
	order     []string
	dirty     map[string]bool
	removing  map[string]bool // ids in a removal: false until its state file is deleted, then true (nothing may write it again)
	held      map[string]bool // queued entries Schedule doesn't start (Hold); replaced whole, never changed
	slotless  int             // cap on torrents in the swarm without a slot; 0 = MaxSlotless (SetSlotlessCap)
	closed    bool            // the time window is closed (SetWindow): Schedule starts nothing but entries started by hand
	winPaused map[string]bool // entries the closing window stopped; only these resume when it opens
	winMu     sync.Mutex      // SetWindow and PauseAll, one at a time; taken before mu
	winDirty  atomic.Bool     // window.json is not what winPaused says: Save writes it again
	winSaveMu sync.Mutex      // saveWinPaused's snapshot and write; taken before mu
	now       map[string]bool // entries started by hand (StartNow): they run beside the slots, not in them
}

// New is a queue saving under dir, holding loaded in the order they were
// added, or as the user last moved them.
func New(dir string, loaded []Entry) *Queue {
	q := &Queue{dir: dir, byID: map[string]Entry{}, dirty: map[string]bool{}}
	loaded = slices.Clone(loaded)
	sort.SliceStable(loaded, func(i, j int) bool { return loaded[i].Added().Before(loaded[j].Added()) })
	// Entries the saved order doesn't know were added after the last move: they go last.
	var saved []string
	if b, err := os.ReadFile(q.orderPath()); err == nil {
		json.Unmarshal(b, &saved)
	}
	place := make(map[string]int, len(saved))
	for i := len(saved) - 1; i >= 0; i-- { // the first of a repeated id wins, as slices.Index did
		place[saved[i]] = i
	}
	rank := func(e Entry) int {
		if i, ok := place[e.ID()]; ok {
			return i
		}
		return len(saved)
	}
	sort.SliceStable(loaded, func(i, j int) bool { return rank(loaded[i]) < rank(loaded[j]) })
	if b, err := os.ReadFile(q.windowPath()); err == nil {
		var ids []string
		json.Unmarshal(b, &ids)
		for _, id := range ids {
			if q.winPaused == nil {
				q.winPaused = map[string]bool{}
			}
			q.winPaused[id] = true
		}
	}
	for _, e := range loaded {
		q.byID[e.ID()] = e
		q.order = append(q.order, e.ID())
	}
	return q
}

// Add puts a new entry at the end of the queue.
func (q *Queue) Add(e Entry) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.byID[e.ID()] = e
	q.order = append(q.order, e.ID())
	q.dirty[e.ID()] = true
}

func (q *Queue) Get(id string) (Entry, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	e := q.byID[id]
	if e == nil {
		return nil, fmt.Errorf("no download %q", id)
	}
	return e, nil
}

// List is every entry in the queue's order: as added, unless moved.
func (q *Queue) List() []Entry {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := make([]Entry, 0, len(q.order))
	for _, id := range q.order {
		// Remove drops byID first and order after Discard has stopped the entry: in between, id has no entry.
		if e := q.byID[id]; e != nil {
			out = append(out, e)
		}
	}
	return out
}

// Replace swaps old for e in its place, unless old was replaced or removed meanwhile.
func (q *Queue) Replace(old, e Entry) error { return q.replace(old, e, false) }

// ReplaceStart is Replace, then starts e: under the same gate as Remove, so a
// removal can't take the row out between the two and leave e running without one.
func (q *Queue) ReplaceStart(old, e Entry) error { return q.replace(old, e, true) }

func (q *Queue) replace(old, e Entry, start bool) error {
	q.startMu.Lock() // ordered against Schedule's starts and Remove, like them
	defer q.startMu.Unlock()
	q.mu.Lock()
	if q.byID[old.ID()] != old || q.inRemoval(old.ID()) {
		q.mu.Unlock()
		return fmt.Errorf("%q changed meanwhile", old.ID())
	}
	q.byID[e.ID()], q.dirty[e.ID()] = e, true
	q.mu.Unlock()
	if start {
		e.Start()
	}
	return nil
}

// Move puts the entry id just before the entry before, or last when before is
// "". The order is what Schedule starts by, and is kept across restarts.
// A queued entry moved before one that holds a slot takes that slot: the
// other goes back to the queue, next after it.
func (q *Queue) Move(id, before string) error {
	q.mu.Lock()
	if q.byID[id] == nil || (before != "" && q.byID[before] == nil) {
		q.mu.Unlock()
		return fmt.Errorf("no download %q", cmp.Or(before, id))
	}
	if id != before {
		q.order = slices.DeleteFunc(q.order, func(x string) bool { return x == id })
		at := len(q.order)
		if before != "" {
			at = slices.Index(q.order, before)
		}
		q.order = slices.Insert(q.order, at, id)
	}
	me, b := q.byID[id], q.byID[before]
	swap := b != nil && b != me && b.Running() && me.Status() == download.StatusQueued && !q.held[id] && !q.closed // closed window: leave it queued
	q.mu.Unlock()
	if swap {
		// Not under saveMu: a download stopping may save its state at once (SaveNow).
		b.Stop(download.StatusQueued)
		me.Start()
	}
	q.saveMu.Lock()
	defer q.saveMu.Unlock()
	q.mu.Lock()
	order := slices.Clone(q.order) // taken now, so the last write has the last move
	q.mu.Unlock()
	return atomicfile.WriteJSON(q.orderPath(), order)
}

// Order puts the entries ids, wherever they are in the queue, in this order
// among the places they hold: the entries between them stay where they are.
func (q *Queue) Order(ids []string) {
	q.saveMu.Lock()
	defer q.saveMu.Unlock()
	q.mu.Lock()
	ids = slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return q.byID[id] == nil })
	want := make(map[string]bool, len(ids))
	for _, id := range ids {
		want[id] = true
	}
	changed, k := false, 0
	for i, id := range q.order {
		if k == len(ids) {
			break
		}
		if want[id] {
			changed = changed || id != ids[k]
			q.order[i] = ids[k]
			k++
		}
	}
	var order []string
	if changed {
		order = slices.Clone(q.order) // only a move is written
	}
	q.mu.Unlock()
	if !changed {
		return
	}
	if err := atomicfile.WriteJSON(q.orderPath(), order); err != nil {
		log.Printf("saving the queue's order: %v", err)
	}
}

// Hold keeps the queued entries ids from starting until a later Hold leaves
// them out: the parts of a split archive that wait for the part before them.
func (q *Queue) Hold(ids map[string]bool) {
	q.mu.Lock()
	q.held = ids
	q.mu.Unlock()
}

// StartNow starts the queued entry id at once, whatever the limit on how many
// run: it runs beside the slots until it stops, and takes none from the others.
func (q *Queue) StartNow(id string) error {
	e, err := q.Get(id)
	if err != nil {
		return err
	}
	if e.Status() != download.StatusQueued || e.Running() {
		return fmt.Errorf("only a queued download can start now")
	}
	q.mu.Lock()
	if q.now == nil {
		q.now = map[string]bool{}
	}
	q.now[id] = true
	q.mu.Unlock()
	return nil // the next Schedule starts it, after the VPN check
}

func (q *Queue) orderPath() string { return filepath.Join(q.dir, "order.json") }

// windowPath holds the ids the closed window paused, so a restart while it is
// closed still lets the next opening resume them.
func (q *Queue) windowPath() string { return filepath.Join(q.dir, "window.json") }

// startIfListed starts e unless Remove has taken it out of the queue: a
// Schedule snapshot can still hold an entry being removed.
func (q *Queue) startIfListed(e Entry) {
	q.WithListed(e, e.Start)
}

// WithListed runs f while e is still the listed entry and removal has not
// started. It holds the same lock that orders starts and removals.
func (q *Queue) WithListed(e Entry, f func()) {
	q.startMu.Lock()
	defer q.startMu.Unlock()
	q.mu.Lock()
	listed := q.byID[e.ID()] == e && !q.inRemoval(e.ID()) // the same instance: Replace may have put another under this id
	q.mu.Unlock()
	if listed {
		f()
	}
}

// inRemoval says whether a Remove of id is under way. q.mu must be held.
func (q *Queue) inRemoval(id string) bool { _, ok := q.removing[id]; return ok }

// Remove discards an entry and its saved state.
func (q *Queue) Remove(id string, deleteFiles bool) error {
	if _, err := q.Get(id); err != nil {
		return err
	}
	_, failed := q.RemoveMany([]string{id}, deleteFiles)
	return failed[id]
}

// RemoveMany discards the entries with these ids (an id in no row is skipped)
// and their saved state. It returns the ids it removed, and the error for each
// id whose state file could not be deleted: that row stays, and its files too,
// as a restart would restore the row.
func (q *Queue) RemoveMany(ids []string, deleteFiles bool) (gone []string, failed map[string]error) {
	goneSet := map[string]bool{}
	for _, id := range ids {
		// The row stays until its state is deleted, so a second Remove, a Replace or
		// a checkpoint meanwhile finds it and is refused, not told it is gone.
		q.startMu.Lock()
		q.mu.Lock()
		e := q.byID[id]
		busy := q.inRemoval(id)
		if e != nil && !busy {
			if q.removing == nil {
				q.removing = map[string]bool{}
			}
			q.removing[id] = false
		}
		q.mu.Unlock()
		q.startMu.Unlock()
		if e == nil {
			continue
		}
		if busy {
			if failed == nil {
				failed = map[string]error{}
			}
			failed[id] = errors.New("being removed already")
			continue
		}
		// The state goes first: only once it is gone is the removal done.
		if err := q.removeState(e); err != nil {
			q.mu.Lock()
			delete(q.removing, id)
			q.dirty[id] = true
			q.mu.Unlock()
			if failed == nil {
				failed = map[string]error{}
			}
			failed[id] = err
			continue
		}
		q.startMu.Lock()
		q.mu.Lock()
		if q.byID[id] == e { // Replace refuses a row in removal: still the instance
			delete(q.byID, id)
		}
		delete(q.now, id)
		delete(q.removing, id)
		q.mu.Unlock()
		q.startMu.Unlock()
		e.Discard(deleteFiles)
		gone, goneSet[id] = append(gone, id), true
	}
	if len(gone) == 0 {
		return nil, failed
	}
	q.saveMu.Lock()
	defer q.saveMu.Unlock()
	q.mu.Lock()
	for _, id := range gone {
		delete(q.dirty, id)
	}
	q.order = slices.DeleteFunc(q.order, func(x string) bool { return goneSet[x] })
	q.mu.Unlock()
	return gone, failed
}

// removeState deletes e's state file. It is out of byID, so no Save writes it back.
func (q *Queue) removeState(e Entry) error {
	kind, _ := e.Saved()
	if kind == "" {
		return nil
	}
	q.saveMu.Lock() // not while a Save that began before is still writing it
	defer q.saveMu.Unlock()
	if err := os.Remove(q.statePath(kind, e.ID())); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	q.mu.Lock()
	q.removing[e.ID()] = true
	q.mu.Unlock()
	return nil
}

func (q *Queue) Pause(id string) error {
	e, err := q.Get(id)
	if err != nil {
		return err
	}
	q.unwinPause(id) // paused by the user now: the window no longer resumes it
	e.Stop(download.StatusPaused)
	return nil
}

func (q *Queue) Resume(id string) error {
	e, err := q.Get(id)
	if err != nil {
		return err
	}
	if !e.Running() {
		e.Resume()
		q.byHand(id)
	}
	return nil
}

// byHand lets the entry id run outside a closed window, like StartNow.
func (q *Queue) byHand(id string) {
	q.mu.Lock()
	if q.closed {
		if q.now == nil {
			q.now = map[string]bool{}
		}
		q.now[id] = true
	}
	q.mu.Unlock()
	q.unwinPause(id)
}

func (q *Queue) PauseAll() {
	// Not between SetWindow's check and its marker: a download it saw running and
	// marked after this cleared the markers would resume when the window opens.
	q.winMu.Lock()
	defer q.winMu.Unlock()
	for _, e := range q.List() {
		q.unwinPause(e.ID()) // paused by the user now: the window no longer resumes it
	}
	q.stopAll(func(Entry) bool { return true }, download.StatusPaused)
}

// stopAll stops the entries which picks, at once: each Stop waits for its
// own connections to end, so one after another the waits would add up.
func (q *Queue) stopAll(which func(Entry) bool, as download.Status) {
	var wg sync.WaitGroup
	for _, e := range q.List() {
		if which(e) {
			wg.Go(func() { e.Stop(as) })
		}
	}
	wg.Wait()
}

func (q *Queue) ResumeAll() {
	for _, e := range q.List() {
		if s := e.Status(); s == download.StatusPaused || s == download.StatusFailed {
			e.Resume()
			q.byHand(e.ID())
		}
	}
}

// SetSlotlessCap sets how many torrents may be in the swarm without a slot at
// once. Lowering it stops none that are already in.
func (q *Queue) SetSlotlessCap(n int) {
	q.mu.Lock()
	q.slotless = n
	q.mu.Unlock()
}

// Schedule starts queued entries while fewer than limit hold a slot, HTTP
// downloads before torrents, each in the queue's order. A queued HTTP download
// that finds no free slot takes one from the latest added torrent that is
// downloading, which goes back to the queue. Under VPN only, an entry waits
// while snap has no tunnel up.
func (q *Queue) Schedule(limit int, snap paths.Snapshot) {
	running := 0
	var queued, yielding, downloading []Entry // downloading: yielding entries holding a slot
	var holding []Entry                       // HTTP downloads holding a slot, oldest first
	var rejoining []Entry                     // seeding or fetching metadata, not started yet
	slotless := 0                             // torrents in the swarm without a slot
	q.mu.Lock()
	held, closed, capSlotless := q.held, q.closed, cmp.Or(q.slotless, MaxSlotless)
	now := maps.Clone(q.now)
	q.mu.Unlock()
	httpWait := paths.For(paths.VPNOnly, snap).Wait
	torrentWait := paths.For(paths.VPNOnly, snap.FirstTunnelsOnly()).Wait
	for _, e := range q.List() {
		if e.VPN() == paths.VPNOnly && ((!e.Yields() && httpWait) || (e.Yields() && torrentWait)) {
			e.PauseForVPN() // never without a tunnel: under VPN only there is no other path
			if e.WaitingForVPN() {
				continue
			}
		} else if e.WaitingForVPN() {
			e.Resume() // a tunnel came up
		}
		if e.DriveBack() {
			e.Resume() // its drive is back
		}
		if now[e.ID()] { // started by hand: it runs outside the count
			if e.Running() {
				continue
			}
			if e.Status() == download.StatusQueued || e.Rejoins() {
				q.startIfListed(e)
				continue
			}
			q.mu.Lock() // it stopped: its next run takes a slot like any
			delete(q.now, e.ID())
			q.mu.Unlock()
		}
		if closed && !e.Running() {
			continue // outside the window nothing starts, a seeding torrent included
		}
		switch {
		case e.Running() && e.Retrying():
		case !e.Running() && e.Active():
			slotless++
		case e.Running():
			running++
			if e.Yields() {
				downloading = append(downloading, e)
			} else {
				holding = append(holding, e)
			}
		case e.Rejoins():
			rejoining = append(rejoining, e)
		case held[e.ID()]:
		case e.Status() == download.StatusQueued && e.Yields():
			yielding = append(yielding, e)
		case e.Status() == download.StatusQueued:
			queued = append(queued, e)
		}
	}
	// Seeds and metadata fetches hold no slot but have their own, generous, cap; the rest wait.
	for _, e := range rejoining {
		if slotless >= capSlotless {
			break
		}
		q.startIfListed(e)
		if e.Active() {
			slotless++
		}
	}
	// The limit went down: the newest give their slots back, torrents first.
	for running > limit {
		var e Entry
		if n := len(downloading); n > 0 {
			e, downloading = downloading[n-1], downloading[:n-1]
		} else if n := len(holding); n > 0 {
			e, holding = holding[n-1], holding[:n-1]
		} else {
			break
		}
		e.Stop(download.StatusQueued)
		running--
	}
	for _, e := range append(queued, yielding...) { // both empty while closed
		if running >= limit {
			if e.Yields() || len(downloading) == 0 {
				return
			}
			downloading[len(downloading)-1].Stop(download.StatusQueued)
			downloading = downloading[:len(downloading)-1]
			running--
		}
		q.startIfListed(e)
		if e.Running() { // a torrent still to be chosen only fetches its files
			running++
		}
	}
}

// MarkDirty notes that an entry changed, to be saved by the next Save.
func (q *Queue) MarkDirty(id string) {
	q.mu.Lock()
	q.dirty[id] = true
	q.mu.Unlock()
}

// Save writes the state of every entry changed since the last Save.
func (q *Queue) Save() {
	if q.winDirty.Load() {
		q.saveWinPaused()
	}
	q.saveMu.Lock()
	defer q.saveMu.Unlock()
	q.mu.Lock()
	var changed []Entry
	for id := range q.dirty {
		if e := q.byID[id]; e != nil && !q.removing[id] {
			changed = append(changed, e)
		}
	}
	q.dirty = map[string]bool{}
	q.mu.Unlock()
	for _, e := range changed {
		kind, st := e.Saved()
		if kind == "" {
			continue // kept in memory only
		}
		if err := atomicfile.WriteJSON(q.statePath(kind, e.ID()), st); err != nil {
			log.Printf("saving %s: %v", e.ID(), err)
			q.MarkDirty(e.ID()) // the next Save tries again
		}
	}
}

// SaveSoon is Save off the caller's goroutine, for the tick: thousands of new
// entries are thousands of fsyncs, which must not stall it. Only one runs at a
// time; if the last is still going, this call does nothing and the dirty
// entries wait for the next.
func (q *Queue) SaveSoon() {
	if !q.saving.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer q.saving.Store(false)
		q.Save()
	}()
}

// SaveNow writes the state of the entry id at once, for a caller that must
// have it on disk before going on. An entry removed, or in removal, reports an error: nothing was saved.
func (q *Queue) SaveNow(id string) error {
	q.saveMu.Lock()
	defer q.saveMu.Unlock()
	q.mu.Lock()
	e, gone := q.byID[id], q.removing[id]
	q.mu.Unlock()
	if e == nil {
		return fmt.Errorf("%q is not in the queue: nothing was saved", id) // a caller must not count on it (an extraction frees bytes after it)
	}
	if gone {
		return errors.New("its removal has deleted the state") // not saved: a caller must not count on it
	}
	kind, st := e.Saved()
	if kind == "" {
		return nil
	}
	return atomicfile.WriteJSON(q.statePath(kind, e.ID()), st)
}

// Close stops every running entry, to queue again at the next start, and saves them all.
func (q *Queue) Close() {
	q.stopAll(Entry.Running, download.StatusQueued)
	for _, e := range q.List() {
		q.MarkDirty(e.ID())
	}
	q.Save()
}

func (q *Queue) statePath(kind, id string) string {
	return filepath.Join(q.dir, kind, id+".json")
}
