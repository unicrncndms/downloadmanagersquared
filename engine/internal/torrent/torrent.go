package torrent

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	atorrent "github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"

	"downloadmanagersquared/engine/internal/archive"
	"downloadmanagersquared/engine/internal/download"
	"downloadmanagersquared/engine/internal/guard"
	"downloadmanagersquared/engine/internal/paths"
	"downloadmanagersquared/engine/internal/rate"
	"downloadmanagersquared/engine/internal/winutil"
)

// Statuses a torrent has beyond an HTTP download's, defined with the others.
const (
	StatusMetadata = download.StatusMetadata
	StatusChoosing = download.StatusChoosing
	StatusChecking = download.StatusChecking
	StatusSeeding  = download.StatusSeeding
)

// State is everything needed to resume a torrent after a restart.
type State struct {
	ID       string          `json:"id"`
	Magnet   download.Secret `json:"magnet"`         // sealed: its trackers can carry a private tracker's passkey
	Info     []byte          `json:"info,omitempty"` // bencoded info dict, once known
	Private  bool            `json:"-"`              // from a private browser window: never saved, gone after a restart
	Dir      string          `json:"dir"`
	Choose   bool            `json:"choose,omitempty"` // the user picks files and folder before it downloads
	AskVPN   bool            `json:"askVpn,omitempty"` // the user picks VPN or not before it joins the swarm
	Skip     []int           `json:"skip,omitempty"`   // indexes of the files not to download
	Name     string          `json:"name,omitempty"`
	Size     int64           `json:"size"`               // of the files to download
	Uploaded int64           `json:"uploaded,omitempty"` // across every run
	VPN      paths.Mode      `json:"vpn,omitempty"`      // which session runs it; a new mode means a new Torrent there
	WaitVPN  bool            `json:"waitVpn,omitempty"`  // paused because no tunnel is up, under VPN only
	Status   download.Status `json:"status"`
	Error    string          `json:"error,omitempty"`
	Added    time.Time       `json:"added"`
	Finished time.Time       `json:"finished,omitzero"` // when the download completed
	Root     string          `json:"root,omitempty"`    // its name on disk when not its own: renamed to keep a file already there
	// Owned are the files it created or adopted, by final path: the only ones it
	// writes over or deletes. Never omitted, and never null once added: a state
	// without it, or with null, is from a version that kept no such record (legacy).
	Owned   []string `json:"owned"`
	Adopted []string `json:"adopted,omitempty"` // of Owned, files that were already there, used once a whole check passes
	Exists  string   `json:"exists,omitempty"`  // the answer about files already there, for its next start: Exists*; "" = the setting

	plainMagnet bool // read with the magnet saved readable, before it was sealed
	legacy      bool // read without Owned: what is on disk at its paths counts as its own, as it did
}

// UnmarshalJSON notes whether the magnet was saved readable, by a version before
// it was sealed, so the state can be saved again sealed right away, and whether
// the state is from a version that kept no record of the torrent's files.
func (st *State) UnmarshalJSON(b []byte) error {
	type saved State // without this method
	if err := json.Unmarshal(b, (*saved)(st)); err != nil {
		return err
	}
	var raw struct {
		Magnet string          `json:"magnet"`
		Owned  json.RawMessage `json:"owned"`
	}
	err := json.Unmarshal(b, &raw)
	st.plainMagnet = err == nil && raw.Magnet != "" && !strings.HasPrefix(raw.Magnet, "dpapi:")
	st.legacy = err == nil && (raw.Owned == nil || string(raw.Owned) == "null")
	return nil
}

// HasPlainMagnet: the state was read with a magnet saved readable, so it
// should be saved again (sealed) without waiting for a change.
func (st State) HasPlainMagnet() bool { return st.plainMagnet }

// PublicMagnet is a magnet link cut down to its info hash and name: no
// trackers, web seeds or peers, which can carry a private tracker's passkey.
func PublicMagnet(magnet string) string {
	m, err := metainfo.ParseMagnetUri(magnet)
	if err != nil {
		return ""
	}
	m.Trackers, m.Params = nil, nil
	return m.String()
}

type Torrent struct {
	s *Session

	mu       sync.Mutex
	st       State
	lts      []*lineTor // the lines carrying it, the main one first; empty unless in the swarm; never changed in place
	stor     storage.ClientImplCloser
	shared   *sharedStorage // stor as every line's client opens it
	cancel   context.CancelFunc
	active   bool       // in the swarm, in any phase
	held     bool       // holds the session's lines (acquire, matched by release)
	opened   bool       // claim settled its files: its lines open their storage
	theirs   []string   // as claim found them: paths holding something that is not the torrent's
	unowned  []int      // as claim found them: files at paths nothing held, the torrent's once written
	claimed  []string   // as claim settled them: its files' paths (diskPaths), for unowned
	slot     bool       // checking or downloading after the queue started it: holds a queue slot
	upBase   int64      // st.Uploaded when this run joined the swarm
	upDone   int64      // what lines that left since then uploaded
	downDone int64      // what lines that left since then downloaded
	balMu    sync.Mutex // see balance
	wake     chan struct{}
	speed    rate.EWMA
	upSpeed  rate.EWMA
	info     *metainfo.Info // st.Info parsed, once needed
	hash     string
	noName   string    // a one-file torrent's name on disk when it has none: its info hash, as the file storage names it
	upSaved  time.Time // when a changed upload count last marked the entry dirty

	verified atomic.Bool // its data was hashed since the engine started

	key      metainfo.Hash   // what the piece completion is kept under: v1, or v2 cut short
	hashHook func(piece int) // tests: called as a piece is read for its hash
	openHook func()          // tests: called as its storage opens, under the shared storage's lock

	// What the swarm looks like, as of the last poll.
	paths               map[string]*pathRate
	peers, seeds, swarm int

	maxConns           int    // the peer limit at gave last: only run's goroutine reads or writes it
	wantKnown          bool   // wantSize was read, so zero means no bytes to fetch
	wantDone, wantSize int64  // of the files to download, as of the last poll
	allIn              bool   // every piece of the files to download passed its hash, as of the last poll
	allInSkip          []int  // the choice allIn was reckoned for
	afterWalk          func() // tests: called in poll between reading what is done and asking whether that is enough
	pmap, pmapPart     string // the chosen pieces as squares, as of the last poll (pieceMap)
	pmapBy             []string
	meter              rate.Meter // done bytes over the ETA window: the speed the time left is reckoned at
	eta                rate.ETA

	owner []*lineTor // under balMu: the line each piece was given to, nil for none

	dupMu     sync.Mutex
	firstLine []*lineTor // under dupMu: the first line that received blocks of each piece
	tick      int        // only run's goroutine
}

// pathRate is a torrent's traffic on one interface.
type pathRate struct {
	peers            int
	read, written    int64 // as the connected peers last counted them
	down, up         int64 // only growing: a peer leaving takes its count with it
	sent, wasted     int64 // the line's whole: what its peers sent since it joined, and what wasn't used
	twice            int64 // of what was used, blocks of pieces another line fetched too
	downRate, upRate rate.EWMA
}

// Add registers a torrent with the session without starting it.
func (s *Session) Add(st State) (*Torrent, error) {
	spec, err := atorrent.TorrentSpecFromMagnetUri(string(st.Magnet))
	if err != nil {
		return nil, err
	}
	// The swarm library panics on a torrent with no identity: refuse it here, at add and restore.
	if spec.InfoHash.IsZero() && !spec.InfoHashV2.Ok {
		return nil, errors.New("the magnet link has no info hash")
	}
	if st.Status == "" {
		st.Status = download.StatusQueued
	}
	if st.Name == "" {
		st.Name = download.SanitizeFilename(spec.DisplayName)
	}
	if st.Owned == nil && !st.legacy {
		st.Owned = []string{} // saved as [], not null: a record, if an empty one
	}
	if st.Size == 0 && st.Info == nil {
		st.Size = -1 // unknown until the metadata arrives
	}
	short := spec.InfoHash // the hash the file storage names a nameless file by: v1, or v2 cut short
	hash := spec.InfoHash.HexString()
	if short.IsZero() {
		short = *spec.InfoHashV2.Value.ToShort()
		hash = spec.InfoHashV2.Value.HexString() // the identity of a v2-only torrent
	}
	return &Torrent{s: s, st: st, hash: hash, key: short, noName: short.HexString(), wake: make(chan struct{}, 1)}, nil
}

// Path is the torrent's file, or its folder when it has several; "" while its
// name is unknown, so nothing ever points at the download folder itself.
func (t *Torrent) Path() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.st.Name == "" {
		return ""
	}
	return filepath.Join(t.st.Dir, t.st.Name)
}

// Summary is what the UI shows: one row like an HTTP download, with each
// interface's peers where an HTTP download has its connections.
func (t *Torrent) Summary() download.Summary {
	t.mu.Lock()
	defer t.mu.Unlock()
	s := download.Summary{
		Kind: download.KindTorrent, ID: t.st.ID, URL: PublicMagnet(string(t.st.Magnet)), Filename: t.st.Name, Dir: t.st.Dir,
		Size: t.st.Size, Status: t.st.Status, Error: t.st.Error, Speed: t.speed.Value(), ETA: -1,
		Links: map[string]download.LinkSummary{}, Added: t.st.Added, Finished: t.st.Finished,
		Uploaded: t.st.Uploaded, VPN: t.st.VPN, AskVPN: t.st.AskVPN, InfoHash: t.hash, WaitVPN: t.st.WaitVPN,
	}
	if t.st.Status == StatusChoosing {
		s.Files = t.filesLocked()
		s.FileCount = len(s.Files)
		for _, f := range s.Files {
			s.FilesSize += f.Size
		}
	}
	s.Size = t.wantedSizeLocked()
	switch {
	case !t.st.Finished.IsZero():
		s.Done = s.Size
		s.Speed = 0
	case t.st.Info != nil:
		// Paused: as of the last poll, as its squares are (files unticked since can make it more).
		s.Done = min(t.wantDone, s.Size)
		if t.active && s.Speed > 0 {
			s.ETA = t.eta.Seconds()
		}
	}
	// Its pieces as squares while unfinished, paused too, as last seen; not while it seeds.
	if t.st.Finished.IsZero() && t.st.Status != StatusSeeding && t.st.Status != StatusChoosing {
		s.Map, s.MapBy, s.MapPart = t.pmap, t.pmapBy, t.pmapPart
		if !t.active { // nothing is being fetched now
			s.Map = strings.Map(func(r rune) rune {
				if r >= '0' && r <= '9' {
					return '.'
				}
				return r
			}, s.Map)
		}
	}
	// Uploaded over what it has of the chosen files, as other clients count it.
	if s.Done > 0 {
		s.Ratio = float64(t.st.Uploaded) / float64(s.Done)
	}
	if t.active {
		s.InSwarm = true
		s.UpSpeed = t.upSpeed.Value()
		s.Peers, s.Seeds, s.Swarm = t.peers, t.seeds, t.swarm
		for id, p := range t.paths {
			if p.peers > 0 {
				s.Links[id] = download.LinkSummary{Status: download.LinkReady, Conns: p.peers,
					Speed: p.downRate.Value(), Up: p.upRate.Value(), Read: p.sent, Wasted: p.wasted, Twice: p.twice}
			}
		}
	}
	return download.Present(s)
}

func (t *Torrent) ID() string { return t.st.ID }

// InfoHash is the torrent's info hash in hex: the same torrent has the same one
// whatever magnet or .torrent it was added from.
func (t *Torrent) InfoHash() string { return t.hash }

// Torrents have no activity log, browser, group, drive retry or extraction
// to download again after a restart.
func (t *Torrent) Log() []download.Event        { return nil }
func (t *Torrent) Browser() string              { return "" }
func (t *Torrent) Group() string                { return "" }
func (t *Torrent) DriveBack() bool              { return false }
func (t *Torrent) RestartCost() (int64, string) { return 0, "" }

func (t *Torrent) Status() download.Status {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.st.Status
}

// Running is whether the torrent holds a queue slot: checking or downloading.
// Seeding holds none.
func (t *Torrent) Running() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.slot
}

// Active is whether the torrent is in the swarm, in any phase.
func (t *Torrent) Active() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.active
}

func (t *Torrent) State() State {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.st
}

// Start joins the swarm. Queued, it downloads the chosen files, then seeds.
// Seeding (after a restart), it checks its data and seeds again. Still to be
// chosen, it only learns the files (if it doesn't know them) and waits in
// StatusChoosing. Only checking and downloading hold a queue slot.
func (t *Torrent) Start() {
	t.mu.Lock()
	if t.active || t.st.Status == download.StatusCompleted {
		t.mu.Unlock()
		return
	}
	// Waiting for the user: the files are known, or the VPN question comes first
	// (learning the files from peers already joins the swarm).
	if t.st.AskVPN || t.st.Choose && t.st.Info != nil {
		t.st.Status = StatusChoosing
		t.mu.Unlock()
		t.changed()
		return
	}
	defer t.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	t.cancel, t.active = cancel, true
	t.slot = !t.st.Choose && t.st.Status != StatusSeeding
	t.st.Error, t.st.WaitVPN = "", false
	if t.st.Info == nil {
		t.st.Status = StatusMetadata
	} else {
		t.st.Status = StatusChecking
	}
	go t.run(ctx)
}

// join puts the torrent in the swarm: the session's lines start if no other
// torrent started them, and the torrent joins each.
func (t *Torrent) join(ctx context.Context) error {
	if err := t.s.acquire(t); err != nil { // the lines' sockets open now, if no other torrent opened them
		return err
	}
	t.mu.Lock()
	if ctx.Err() != nil {
		t.mu.Unlock()
		t.s.release(t)
		return ctx.Err()
	}
	t.held = true
	pc := t.completion()
	shared := &sharedStorage{pc: pc, read: t.hashHook, hook: t.openHook}
	t.stor = storage.NewFileOpts(storage.NewFileClientOpts{
		ClientBaseDir: t.st.Dir, PieceCompletion: pc,
		FilePathMaker: func(o storage.FilePathMakerOpts) string { return filepath.Join(diskParts(shared.root, o.File)...) },
		Logger:        libLog("torrent storage", slog.LevelWarn), // a .part it can't flush or promote
	})
	shared.ClientImpl = t.stor
	t.shared = shared
	t.upBase, t.upDone, t.downDone, t.maxConns = t.st.Uploaded, 0, 0, 0
	t.mu.Unlock()
	if err := t.syncLines(ctx); err != nil && len(t.lineTors()) == 0 {
		return err
	}
	return nil
}

// waitMain waits until some line carries the torrent, and returns the torrent
// on the main one; nil if ctx ends first. Lines change as interfaces come and go.
func (t *Torrent) waitMain(ctx context.Context) *atorrent.Torrent {
	for {
		if at := t.main(); at != nil {
			return at
		}
		select {
		case <-ctx.Done():
			return nil
		case <-t.wake:
			t.syncLines(ctx)
		}
	}
}

// waitInfo waits until the torrent's info is known, from a line's peers (a
// magnet link) or the start, and returns the torrent that has it; nil if ctx ends first.
func (t *Torrent) waitInfo(ctx context.Context) *atorrent.Torrent {
	for {
		at := t.waitMain(ctx)
		if at == nil {
			return nil
		}
		select {
		case <-at.GotInfo():
			return at
		case <-ctx.Done():
			return nil
		case <-t.wake: // the main line may be another by now
			t.syncLines(ctx)
		}
	}
}

// run is the torrent's own goroutine. A panic in it fails this torrent, not
// the engine; one while t.mu is held leaves the torrent hanging instead.
func (t *Torrent) run(ctx context.Context) {
	defer func() {
		p := recover()
		if p == nil {
			return
		}
		err := guard.Recovered("the torrent", p)
		t.mu.Lock() // a snapshot may hold it a moment; held by the panic itself, this goroutine waits for ever instead of the engine dying
		if ctx.Err() == nil {
			t.dropLocked()
			t.st.Status, t.st.Error = download.StatusFailed, download.UserText(err)
		}
		t.mu.Unlock()
		t.changed()
	}()
	t.runLoop(ctx)
}

func (t *Torrent) runLoop(ctx context.Context) {
	err := t.join(ctx)
	if err != nil {
		t.mu.Lock()
		if ctx.Err() == nil {
			t.dropLocked()
			t.st.Status, t.st.Error = download.StatusFailed, download.UserText(err)
		}
		t.mu.Unlock()
		t.changed()
		return
	}
	t.changed()
	at := t.waitInfo(ctx)
	if at == nil {
		return
	}
	if !t.update(ctx, func() {
		// Peers choose the name; never let it be a path.
		t.st.Name, t.st.Size = t.rootLocked(at.Info()), at.Length()
		t.st.Info = at.Metainfo().InfoBytes
		t.st.Status = StatusChecking
		if p := samePath(diskPaths(t.st.Dir, t.rootLocked(at.Info()), at.Info())); p != "" {
			t.dropLocked()
			t.st.Status = download.StatusFailed
			t.st.Error = "Two of its files would have the same name on Windows (" + filepath.Base(p) + ")"
		} else if t.st.Choose {
			t.dropLocked()
			t.st.Status = StatusChoosing
		}
	}) {
		return
	}
	if s := t.State().Status; s == StatusChoosing || s == download.StatusFailed {
		return
	}
	legacy := t.State().legacy
	if !t.claim(ctx, at.Info()) {
		return
	}
	// The file storage trusts a full-size file and distrusts a .part one without
	// reading either, so hash whatever is on disk unless the pieces kept as
	// complete can be trusted. Decided before the storage opens: opening it
	// keeps every full-size file's pieces as complete.
	verify := legacy || t.mustVerify(at)
	t.mu.Lock()
	t.opened = true
	if t.shared != nil { // read as the storage opens: by this goroutine, or by addLine after it reads opened
		t.shared.protect, t.shared.foreign = t.protectedPiecesLocked(at.Info())
		t.shared.root = t.rootLocked(at.Info())
		t.shared.wrote = newWrites(at.Info(), t.claimed)
	}
	adopting := len(t.st.Adopted) > 0
	t.mu.Unlock()
	if adopting { // a file already there goes to no peer before its whole check passed
		for _, lt := range t.lineTors() {
			lt.at.DisallowDataUpload()
		}
	}
	if err := t.openStorage(ctx); err != nil {
		t.update(ctx, func() {
			t.dropLocked()
			t.st.Status, t.st.Error = download.StatusFailed, "Its files can't be opened: "+err.Error()
		})
		return
	}
	t.syncLines(ctx) // the other lines get the info from here
	// The check queues one piece at a time, so between two pieces nothing is
	// "checking": it is over only when VerifyDataContext returns. Only a whole
	// check counts as verified; a paused one runs again at the next start.
	main := t.waitMain(ctx)
	pending := main != nil && verify && t.hasData(main)
	var check chan error
	if !t.poll(ctx, pollEvery, false, func() bool {
		if pending && check == nil { // first, or again on the main line after the last one left
			at := t.main()
			if at == nil {
				return false
			}
			check = make(chan error, 1)
			go func() { check <- at.VerifyDataContext(ctx) }()
			return false
		}
		if check != nil {
			select {
			case err := <-check:
				check = nil
				if err == nil && ctx.Err() == nil {
					pending = false
					t.verified.Store(true)
				}
			default:
			}
		}
		return !pending && !t.checking()
	}) {
		return
	}
	if !t.update(ctx, func() {
		if len(t.lts) > 0 {
			t.settleAdoptedLocked(at.Info(), viewOf(t.lts[0].at, at.Info().NumPieces()).complete)
		}
	}) || t.Status() == download.StatusFailed {
		return
	}
	if adopting { // the check passed: lines joining from now on upload as they join (syncLines)
		for _, lt := range t.lineTors() {
			lt.allowUploads(t.s.maxPeers())
		}
	}
	complete := func() bool { // reads the choice afresh: SetFiles may change it while this runs
		t.mu.Lock()
		defer t.mu.Unlock()
		return t.completeLocked()
	}
	// Until the seeding update finds the choice complete under the same lock as
	// SetFiles: a file ticked as the old choice finished is fetched too.
	notify := false
	for finished := false; !finished; {
		if !complete() {
			t.mu.Lock()
			need, dir := t.wantedSizeLocked()-t.wantDone, t.st.Dir
			t.mu.Unlock()
			if msg := spaceShort(dir, need); msg != "" {
				t.update(ctx, func() {
					t.dropLocked()
					t.st.Status, t.st.Error = download.StatusFailed, msg
				})
				return
			}
			if !t.update(ctx, func() { t.st.Status = download.StatusRunning }) {
				return
			}
			if !t.poll(ctx, pollEvery, true, complete) {
				return
			}
		}
		if !t.update(ctx, func() {
			if finished = t.completeLocked(); !finished {
				return
			}
			notify = t.st.Finished.IsZero()
			if notify {
				t.st.Finished = time.Now()
			}
			t.st.Status, t.slot = StatusSeeding, false
		}) {
			return
		}
	}
	if f := t.s.cfg.Finished; notify && f != nil {
		f(t)
	}
	if !t.poll(ctx, seedEvery, false, func() bool {
		t.mu.Lock()
		defer t.mu.Unlock()
		size := t.wantedSizeLocked()
		return size == 0 || size > 0 && float64(t.st.Uploaded) >= t.s.ratio()*float64(size)
	}) {
		return
	}
	t.update(ctx, func() {
		t.dropLocked()
		t.st.Status = download.StatusCompleted
	})
}

const (
	dhtEvery   = 10 * time.Minute
	dhtSoon    = 30 * time.Second // when it announced nowhere: no interface yet, or every DHT refused
	dhtTimeout = 2 * time.Minute
)

// announceDHT looks the torrent up on its line's DHT, and announces it there,
// until the line leaves the torrent. Private torrents stay off the DHT (a
// magnet link's torrent counts as public until its info says otherwise).
func (t *Torrent) announceDHT(lt *lineTor) {
	ctx := lt.ctx
	for {
		next := dhtSoon
		for _, ds := range lt.is.dhtServers() {
			if private(lt.at) || ctx.Err() != nil {
				break
			}
			done, stop, err := lt.at.AnnounceToDht(ds)
			if err != nil {
				continue
			}
			next = dhtEvery
			select {
			case <-done:
			case <-time.After(dhtTimeout):
			case <-ctx.Done():
			}
			stop()
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(next):
		}
	}
}

// upSaveEvery is how seldom a changed upload count alone is worth a state write.
const upSaveEvery = 30 * time.Second

// now is the clock update throttles by; tests replace it.
var now = time.Now

// update changes the state under the lock, unless the torrent left the swarm
// (ctx, its run's, ended), and reports whether it did. It marks the
// entry dirty only if a saved field changed; the upload count alone counts at
// most every upSaveEvery, so an idle seeder does not rewrite its state file.
func (t *Torrent) update(ctx context.Context, f func()) bool {
	t.mu.Lock()
	if ctx.Err() != nil {
		t.mu.Unlock()
		return false
	}
	old := t.st
	f()
	save := old.Status != t.st.Status || old.Error != t.st.Error || old.Size != t.st.Size ||
		len(old.Info) != len(t.st.Info) || !slices.Equal(old.Skip, t.st.Skip) || old.Root != t.st.Root ||
		!slices.Equal(old.Owned, t.st.Owned) || !slices.Equal(old.Adopted, t.st.Adopted) || old.Exists != t.st.Exists
	if !save && old.Uploaded != t.st.Uploaded && now().Sub(t.upSaved) >= upSaveEvery {
		save = true
	}
	if save {
		t.upSaved = now()
	}
	t.mu.Unlock()
	if save {
		t.changed()
	}
	return true
}

// A seeding torrent only has the ratio and the upload speed to keep, so it polls slower.
const (
	pollEvery = 500 * time.Millisecond
	seedEvery = 2 * time.Second
)

// freeSpace is a var for tests.
var freeSpace = winutil.FreeSpace

// spaceShort says so when dir's drive has less than need bytes free, "" if it has enough or it is not known.
func spaceShort(dir string, need int64) string {
	free, err := freeSpace(dir)
	if err != nil || need <= 0 || free >= need {
		return ""
	}
	return fmt.Sprintf("Not enough space in %s: it needs %s more, %s is free", dir, download.Human(need), download.Human(free))
}

// wantedSizeLocked is the size of the files chosen to download, once known;
// the whole torrent's until then.
func (t *Torrent) wantedSizeLocked() int64 {
	if t.wantKnown || t.wantSize > 0 {
		return t.wantSize
	}
	if len(t.st.Skip) > 0 { // not polled yet (a restored row): from the files and the choice
		if info, err := t.infoLocked(); err == nil {
			var size int64
			skipped := skipSet(t.st.Skip)
			for i, f := range info.UpvertedFiles() {
				if !has(skipped, i) {
					size += f.Length
				}
			}
			return size
		}
	}
	return t.st.Size
}

// followMaxPeers sets each line's peer limit to the session's, when it changed:
// the setting. A line joining sets its own.
func (t *Torrent) followMaxPeers(lts []*lineTor) {
	if m := t.s.maxPeers(); m != t.maxConns {
		for _, lt := range lts {
			lt.at.SetMaxEstablishedConns(m)
		}
		t.maxConns = m
	}
}

// checking is whether any line is hashing pieces or has them queued.
func (t *Torrent) checking() bool {
	return slices.ContainsFunc(t.lineTors(), func(lt *lineTor) bool { return checking(lt.at) })
}

// poll keeps the lines in step and the speeds and upload count current until
// done reports true, and reports false if the torrent left the swarm first.
// fetch: the torrent downloads, so the pieces to fetch are set.
func (t *Torrent) poll(ctx context.Context, every time.Duration, fetch bool, done func() bool) bool {
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		t.syncLines(ctx)
		lts := t.lineTors()
		t.followMaxPeers(lts)
		var peers, seeds, swarm int
		uploaded := t.upDone
		// Fetched from peers since the start: the speed and the time left are reckoned
		// from it, not from what is done, which counts the data on disk at the start too.
		fetched := t.downDone
		for _, lt := range lts {
			st := lt.at.Stats()
			uploaded += st.BytesWrittenData.Int64()
			fetched += st.BytesReadUsefulData.Int64()
			peers, seeds, swarm = peers+st.ActivePeers, seeds+st.ConnectedSeeders, swarm+st.TotalPeers
			lt.rate.Update(st.BytesReadUsefulData.Int64(), every)
		}
		t.tick++
		t.balance(lts, fetch, t.tick) // before reading what is done: it makes the lines agree
		byPath := map[string]ifacePeers{}
		for _, lt := range lts {
			byPath[lt.is.ID] = lt.peers()
		}
		window := t.s.etaWindow() // read outside t.mu: it asks the engine
		now := time.Now()
		if !t.update(ctx, func() {
			if len(lts) > 0 && lts[0].at.Info() != nil { // the one walk of the files: Summary and the finish check read it
				t.wantDone, t.wantSize = wanted(lts[0].at, t.st.Skip)
				t.wantKnown = true
				t.allIn, t.allInSkip = allVerified(lts[0].at, t.st.Skip), t.st.Skip
				t.recordWrittenLocked()
				t.pmap, t.pmapBy, t.pmapPart = t.pieceMapOf(lts[0].at)
			}
			t.speed.Update(fetched, every)
			// The time left uses the long window, as an HTTP download's does.
			t.meter.Window = window
			t.meter.Add(now, fetched)
			t.eta.Update(now, t.wantSize-t.wantDone, t.meter.Rate())
			t.upSpeed.Update(uploaded, every)
			t.st.Uploaded = t.upBase + uploaded
			t.peers, t.seeds, t.swarm = peers, seeds, swarm
			t.ratesLocked(byPath, every)
		}) {
			return false
		}
		if t.afterWalk != nil {
			t.afterWalk()
		}
		if done() {
			return true
		}
		for waiting := true; waiting; {
			select {
			case <-ctx.Done():
				return false
			case <-tick.C:
				waiting = false
			case <-t.wake: // lines changed, or files were chosen: act at once
				t.syncLines(ctx)
				t.balance(t.lineTors(), fetch, t.tick)
			}
		}
	}
}

// ratesLocked turns each interface's byte counts into speeds.
func (t *Torrent) ratesLocked(byPath map[string]ifacePeers, every time.Duration) {
	if t.paths == nil {
		t.paths = map[string]*pathRate{}
	}
	for id := range t.paths {
		if _, ok := byPath[id]; !ok {
			byPath[id] = ifacePeers{} // no peers left: speeds wind down
		}
	}
	for id, now := range byPath {
		p := t.paths[id]
		if p == nil {
			p = &pathRate{}
			t.paths[id] = p
		}
		p.down += max(now.read-p.read, 0)
		p.up += max(now.written-p.written, 0)
		p.peers, p.read, p.written = now.n, now.read, now.written
		p.sent, p.wasted, p.twice = now.sent, now.wasted, now.twice
		p.downRate.Update(p.down, every)
		p.upRate.Update(p.up, every)
	}
}

// skipSet is skip as a set: a torrent with most files unticked has a skip list
// nearly as long as its file list, and a list search per file is quadratic.
func skipSet(skip []int) map[int]struct{} {
	m := make(map[int]struct{}, len(skip))
	for _, i := range skip {
		m[i] = struct{}{}
	}
	return m
}

func has(m map[int]struct{}, i int) bool { _, ok := m[i]; return ok }

// wanted is how much of the files to download is done, and their size.
func wanted(at *atorrent.Torrent, skip []int) (done, size int64) {
	if len(skip) == 0 { // no per-file walk: it takes the client lock per file
		return at.BytesCompleted(), at.Length()
	}
	skipped := skipSet(skip)
	for i, f := range at.Files() {
		if _, no := skipped[i]; !no {
			done += f.BytesCompleted()
			size += f.Length()
		}
	}
	return done, size
}

// completeLocked is whether every piece of the files to download now passed
// its hash: as of the last poll, and for the choice as it is now.
func (t *Torrent) completeLocked() bool {
	return t.allIn && slices.Equal(t.allInSkip, t.st.Skip)
}

// allVerified is whether every piece of the files to download is complete,
// which the swarm library says only once its hash passed, and none is being
// hashed (again).
func allVerified(at *atorrent.Torrent, skip []int) bool {
	v := viewOf(at, at.NumPieces())
	if v.checking {
		return false
	}
	for i, w := range wantedPieces(at, skip) {
		if w && !v.complete[i] {
			return false
		}
	}
	return true
}

// pieceMapOf is the chosen pieces of at as squares (pieceMap), with the line
// that first received each in this run.
func (t *Torrent) pieceMapOf(at *atorrent.Torrent) (string, []string, string) {
	n := at.NumPieces()
	v := viewOf(at, n)
	first := make([]string, n)
	t.dupMu.Lock()
	for i, lt := range t.firstLine {
		if lt != nil && i < n {
			first[i] = lt.is.ID
		}
	}
	t.dupMu.Unlock()
	return pieceMap(v.complete, v.partial, wantedPieces(at, t.st.Skip), first)
}

// Choose sets which files to download (one flag per file, in the torrent's
// order) and the folder to save into ("" keeps the current one), and queues the
// torrent. Only a torrent waiting in StatusChoosing takes a choice.
func (t *Torrent) Choose(files []bool, dir string) error {
	t.mu.Lock()
	if t.st.Status != StatusChoosing {
		t.mu.Unlock()
		return errors.New("the files of this torrent can't be chosen now")
	}
	info, err := t.infoLocked()
	if err != nil {
		t.mu.Unlock()
		return err
	}
	all := info.UpvertedFiles()
	if len(files) != len(all) {
		t.mu.Unlock()
		return fmt.Errorf("got a choice for %d files, the torrent has %d", len(files), len(all))
	}
	skip, size, err := choice(all, files)
	if err != nil {
		t.mu.Unlock()
		return err
	}
	if dir != "" {
		t.st.Dir = dir
	}
	t.st.Skip, t.st.Size, t.st.Choose = skip, size, false
	t.st.Status = download.StatusQueued
	t.mu.Unlock()
	t.changed()
	return nil
}

// choice turns the ticked files into the indexes to skip and the size wanted.
func choice(all []metainfo.FileInfo, files []bool) (skip []int, size int64, err error) {
	if len(files) != len(all) {
		return nil, 0, fmt.Errorf("got a choice for %d files, the torrent has %d", len(files), len(all))
	}
	for i, on := range files {
		if on {
			size += all[i].Length
		} else {
			skip = append(skip, i)
		}
	}
	if len(skip) == len(files) {
		return nil, 0, errors.New("choose at least one file")
	}
	return skip, size, nil
}

// applySkip tells the swarm which files to fetch.
func applySkip(at *atorrent.Torrent, skip []int) {
	skipped := skipSet(skip)
	for i, f := range at.Files() {
		if _, no := skipped[i]; no {
			f.SetPriority(atorrent.PiecePriorityNone)
		} else {
			f.Download()
		}
	}
}

// SetFiles changes which files to download (one flag per file) after the
// choice was made, also while the torrent runs. Once the whole download is
// done it is refused: a finished torrent seeds what it has.
func (t *Torrent) SetFiles(files []bool) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.st.Status == StatusChoosing || !t.st.Finished.IsZero() {
		return errors.New("the files of this torrent can't be changed now")
	}
	info, err := t.infoLocked()
	if err != nil {
		return err
	}
	skip, size, err := choice(info.UpvertedFiles(), files)
	if err != nil {
		return err
	}
	// Once claim settled its files, a file ticked now must not write into one that is not its own.
	if t.opened {
		t.recordWrittenLocked() // a file it wrote is no conflict
		paths := diskPaths(t.st.Dir, t.rootLocked(info), info)
		if c := t.conflictsLocked(info, paths, skip); len(c) > 0 {
			return fmt.Errorf("%s is already there and is not this torrent's: move it away first", filepath.Base(paths[c[0]]))
		}
	}
	t.st.Skip, t.st.Size = skip, size
	// Only while downloading does run apply it (balance); before that it applies the choice itself.
	t.wakeUp()
	go t.changed()
	return nil
}

// Files lists the files with how much of each is done.
func (t *Torrent) Files() []download.FileSummary {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.filesLocked()
}

// infoLocked parses the kept info dict.
func (t *Torrent) infoLocked() (*metainfo.Info, error) {
	if t.info == nil {
		if t.st.Info == nil {
			return nil, errors.New("the torrent's files aren't known yet")
		}
		var info metainfo.Info
		if err := bencode.Unmarshal(t.st.Info, &info); err != nil {
			return nil, err
		}
		t.info = &info
	}
	return t.info, nil
}

// filesLocked lists the torrent's files for the add step, nil while unknown.
func (t *Torrent) filesLocked() []download.FileSummary {
	info, err := t.infoLocked()
	if err != nil {
		return nil
	}
	var out []download.FileSummary
	skipped := skipSet(t.st.Skip)
	for i, f := range info.UpvertedFiles() {
		p := info.BestName()
		if info.IsDir() {
			p = strings.Join(f.BestPath(), "/")
		}
		fs := download.FileSummary{Path: p, Size: f.Length, Selected: !has(skipped, i)}
		if len(t.lts) > 0 {
			if files := t.lts[0].at.Files(); i < len(files) {
				fs.Done = files[i].BytesCompleted()
			}
		}
		out = append(out, fs)
	}
	return out
}

// hasData is whether any of the torrent's files, finished or partial, is on disk.
// mustVerify: the pieces' completion as kept can't be trusted for what is on
// disk. It isn't kept between runs (no Completion), the engine last stopped
// uncleanly and this torrent wasn't hashed since (a piece is marked complete
// before its bytes are flushed), or nothing is kept of this torrent: no piece
// at all has a kept state. Any piece, not the first: a big torrent fetched
// rarest-first may not have piece 0 yet, and hashing all of it at every start
// showed its progress as lost until the check ended.
func (t *Torrent) mustVerify(at *atorrent.Torrent) bool {
	t.mu.Lock()
	adopted := len(t.st.Adopted) > 0 // files already there: hashed whole before any piece counts
	t.mu.Unlock()
	pc := t.s.cfg.Completion
	if adopted || pc == nil || t.s.cfg.Unclean && !t.verified.Load() {
		return true
	}
	return !keptAny(pc, at.InfoHash(), at.NumPieces())
}

// keptAny is whether pc has a state for any of the torrent's n pieces.
func keptAny(pc storage.PieceCompletion, ih metainfo.Hash, n int) bool {
	for i := range n {
		c, err := pc.Get(metainfo.PieceKey{InfoHash: ih, Index: i})
		if err != nil {
			return false
		}
		if c.Ok {
			return true
		}
	}
	return false
}

func (t *Torrent) hasData(at *atorrent.Torrent) bool {
	t.mu.Lock()
	dir, root := t.st.Dir, t.rootLocked(at.Info())
	t.mu.Unlock()
	for _, p := range diskPaths(dir, root, at.Info()) {
		if p == "" {
			continue
		}
		for _, q := range []string{p, p + ".part"} {
			if _, err := os.Stat(q); err == nil {
				return true
			}
		}
	}
	return false
}

// checking is whether any piece is being hashed or waits to be.
func checking(at *atorrent.Torrent) bool {
	for _, r := range at.PieceStateRuns() {
		if r.Checking {
			return true
		}
	}
	return false
}

// maxPeers is how many peers a torrent may have connected on each line, which is
// a peer of its own: the setting. Torrents follow it as it changes
// (Torrent.followMaxPeers).
func (s *Session) maxPeers() int {
	n := 50 // the client's own default
	if s.cfg.PeersPerLine != nil {
		if v := s.cfg.PeersPerLine(); v > 0 {
			n = v
		}
	}
	return n
}

// etaWindow is how long the speed behind a torrent's time left is averaged over.
func (s *Session) etaWindow() time.Duration {
	if s.cfg.ETAWindow != nil {
		if w := s.cfg.ETAWindow(); w > 0 {
			return w
		}
	}
	return time.Minute
}

func (s *Session) ratio() float64 {
	if s.cfg.Ratio == nil {
		return 0
	}
	return s.cfg.Ratio()
}

// Stop leaves the swarm; as is the status to show afterwards (paused or queued).
func (t *Torrent) Stop(as download.Status) {
	t.mu.Lock()
	if t.active {
		t.dropLocked()
	}
	// Already stopped, only the status changes, which is how resume re-queues.
	if t.st.Status != download.StatusCompleted {
		t.st.Status, t.st.Error, t.st.WaitVPN = as, "", false
	}
	t.mu.Unlock()
	t.changed()
}

// Resume lets a stopped torrent run again: queued, or once its download
// completed, seeding, which takes no queue slot.
func (t *Torrent) Resume() {
	if !t.State().Finished.IsZero() {
		t.Stop(StatusSeeding)
		return
	}
	t.Stop(download.StatusQueued)
}

// Discard stops the torrent for good. With deleteFiles, unfinished files go;
// once its download completed (seeding, or checking to seed again) they are the user's.
// Only files the torrent created go, never a folder by name: its name may be
// that of a folder the user already had, and a file of its name may be one
// the user had before it.
func (t *Torrent) Discard(deleteFiles bool) {
	finished := t.Status() == download.StatusCompleted || !t.State().Finished.IsZero()
	t.Stop(download.StatusPaused)
	if !deleteFiles || finished {
		return
	}
	t.DeleteFiles(os.Remove)
}

// DeleteFiles deletes the torrent's own files with del, each with its .part,
// then the folders that leaves empty, up to the save folder: never a file it
// did not create or adopt, nor one still being checked for adoption. It
// returns the first error but del's not-exist.
func (t *Torrent) DeleteFiles(del func(string) error) error {
	t.mu.Lock()
	t.recordWrittenLocked()
	owned, adopted, dir := slices.Clone(t.ownedLocked()), t.st.Adopted, filepath.Clean(t.st.Dir)
	t.mu.Unlock()
	var first error
	for _, p := range owned {
		if slices.Contains(adopted, p) {
			continue
		}
		for _, q := range []string{p + ".part", p} {
			if !exists(q) {
				continue
			}
			if err := del(q); err != nil && !errors.Is(err, os.ErrNotExist) && first == nil {
				first = err
			}
		}
		for d := filepath.Dir(p); len(d) > len(dir) && os.Remove(d) == nil; d = filepath.Dir(d) {
		}
	}
	return first
}

// ownedLocked are the files the torrent created or adopted; for a state from
// an older version not started since (legacy), legacyOwned.
func (t *Torrent) ownedLocked() []string {
	if !t.st.legacy {
		return t.st.Owned
	}
	info, err := t.infoLocked()
	if err != nil {
		return nil
	}
	return legacyOwned(diskPaths(t.st.Dir, t.rootLocked(info), info), t.st.Skip, t.ranLocked(info))
}

// diskPaths are where the file storage keeps the torrent's files under dir,
// in the torrent's order: dir/name for one file, dir/name/path for several.
// A path that would leave dir (peers choose them) is "": the storage refuses
// to open it, and Discard must not delete it.
func diskPaths(dir, root string, info *metainfo.Info) []string {
	var out []string
	for _, f := range info.UpvertedFiles() {
		p := filepath.Join(append([]string{dir}, diskParts(root, &f)...)...)
		if rel, err := filepath.Rel(dir, p); err != nil || !filepath.IsLocal(rel) || rel == "." { // no name: the storage names it otherwise
			p = ""
		}
		out = append(out, p)
	}
	return out
}

// diskParts is file f's path under the save folder, the storage's
// FilePathMaker: the torrent's name, then f's path, each part cleaned for
// Windows. Peers choose them, and a ':' left in would write the data to an
// alternate data stream of another file. Nothing is cut short (as
// SanitizeFilename cuts at 200 bytes): two long names that differ only at
// their end would become one file. So a name that worked before is unchanged,
// and a torrent fetched under it keeps its data.
func diskParts(root string, f *metainfo.FileInfo) []string {
	var parts []string
	if root != "" {
		parts = append(parts, root)
	}
	for _, p := range f.BestPath() {
		parts = append(parts, diskPart(p))
	}
	return parts
}

// diskName is the torrent's name on disk (st.Name): "" when it has none.
func diskName(info *metainfo.Info) string {
	if n := info.BestName(); n != metainfo.NoName {
		return diskPart(n)
	}
	return ""
}

func diskPart(p string) string {
	return cmp.Or(archive.CleanPart(strings.NewReplacer(`/`, "_", `\`, "_").Replace(p)), "_")
}

// samePath is a path two of the torrent's files would share once cleaned
// ("a?b" and "a*b" are both "a_b"; Windows ignores case), "" when none do.
func samePath(paths []string) string {
	seen := map[string]bool{}
	for _, p := range paths {
		k := strings.ToLower(p)
		if p != "" && seen[k] {
			return p
		}
		seen[k] = true
	}
	return ""
}

// Yields is true: torrents queue behind HTTP downloads and give their slot to one.
func (t *Torrent) Yields() bool { return true }

// Retrying is false: a torrent with no peers yet still holds its slot, as it
// gives it to any queued HTTP download anyway.
func (t *Torrent) Retrying() bool { return false }

// Rejoins is whether the torrent should rejoin the swarm without a slot:
// seeding, or fetching its metadata.
func (t *Torrent) Rejoins() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return !t.active && (t.st.Status == StatusSeeding || t.st.Status == StatusMetadata)
}

// Added is when the torrent was added.
// SourceURL is the magnet link the torrent was added from.
func (t *Torrent) SourceURL() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.st.Magnet)
}

func (t *Torrent) Added() time.Time { return t.st.Added } // fixed when added: no lock needed

// Saved is the torrent's kind and the state that resumes it after a restart.
func (t *Torrent) Saved() (string, any) {
	st := t.State()
	if st.Private {
		return "", st // no state file: the queue saves nothing for it
	}
	return "torrents", st
}

// VPN is the torrent's VPN mode.
func (t *Torrent) VPN() paths.Mode { return t.st.VPN } // fixed for this Torrent: no lock needed

// PauseForVPN leaves the swarm because no tunnel is up, under VPN only; the
// engine queues it again once one is. Only a torrent in the swarm or waiting
// to join it pauses: one the user paused, or that is finished, stays as it is.
func (t *Torrent) PauseForVPN() {
	t.mu.Lock()
	if s := t.st.Status; !t.active && s != download.StatusQueued && s != StatusSeeding && s != StatusMetadata {
		t.mu.Unlock()
		return
	}
	if t.active {
		t.dropLocked()
	}
	t.st.Status, t.st.WaitVPN = download.StatusPaused, true
	t.st.Error = "Waiting for the VPN: nothing is sent outside it. It resumes by itself once the VPN is connected."
	t.mu.Unlock()
	t.changed()
}

// WaitingForVPN is whether the torrent paused only because no tunnel was up.
func (t *Torrent) WaitingForVPN() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.st.Status == download.StatusPaused && t.st.WaitVPN
}

func (t *Torrent) dropLocked() {
	t.cancel()
	for _, lt := range t.lts {
		t.drop(lt)
	}
	if t.stor != nil {
		if t.shared != nil {
			t.shared.settle()
		}
		t.stor.Close()
		t.recordWrittenLocked()
	}
	t.balMu.Lock()
	t.owner = nil
	t.balMu.Unlock()
	t.dupMu.Lock()
	t.firstLine = nil
	t.dupMu.Unlock()
	t.lts, t.stor, t.shared, t.active, t.slot, t.allIn, t.opened = nil, nil, nil, false, false, false, false
	t.speed, t.upSpeed = rate.EWMA{}, rate.EWMA{}
	t.meter, t.eta = rate.Meter{}, rate.ETA{}
	t.paths, t.peers, t.seeds, t.swarm = nil, 0, 0, 0
	if t.held {
		t.held = false
		t.s.release(t) // the last torrent out closes the session's sockets
	}
}

func (t *Torrent) changed() {
	if f := t.s.cfg.Changed; f != nil {
		f(t)
	}
}
