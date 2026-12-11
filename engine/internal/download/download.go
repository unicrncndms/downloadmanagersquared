// Package download fetches one file over several interfaces at once. Each
// interface has its own link to the file and runs several range requests; idle
// connections take over the far end of the slowest connection's chunk.
package download

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"downloadmanagersquared/engine/internal/guard"
	"downloadmanagersquared/engine/internal/paths"
	"downloadmanagersquared/engine/internal/rate"
	"downloadmanagersquared/engine/internal/winutil"
)

const (
	minSplit    = 4 << 20   // never create a chunk smaller than this by splitting
	bufSize     = 256 << 10 // read/write unit per connection
	diskReserve = 256 << 20 // pause when free space falls below this
	partSuffix  = ".dms.part"
)

// stallTimeout is a var so tests can shorten it.
var stallTimeout = 30 * time.Second

// tickEvery and stepEvery pace a download's loop and a set's or folder's steps.
// Tests shorten them (main_test.go).
var tickEvery, stepEvery = 500 * time.Millisecond, 200 * time.Millisecond

type Status string

const (
	StatusQueued    Status = "queued"
	StatusRunning   Status = "running"
	StatusPaused    Status = "paused"
	StatusVerifying Status = "verifying"
	StatusCompleted Status = "completed"
	StatusFailed    Status = "failed"

	// A torrent's statuses beyond an HTTP download's. A torrent done seeding is StatusCompleted.
	StatusMetadata Status = "metadata" // a magnet link learning the torrent's files from peers
	StatusChoosing Status = "choosing" // waiting for the user to pick files and a folder
	StatusChecking Status = "checking" // hashing data already on disk
	StatusSeeding  Status = "seeding"  // complete, uploading until the ratio target
)

type Range struct {
	Start int64 `json:"start"`
	End   int64 `json:"end"` // exclusive
}

// State is everything needed to resume a download after a restart.
type State struct {
	ID          string           `json:"id"`
	URL         string           `json:"url"`
	PageURL     string           `json:"pageUrl,omitempty"`
	Cookie      Secret           `json:"cookie,omitempty"`
	Login       Secret           `json:"login,omitempty"`   // FTP: "user:password" from the link, which is saved and shown without it
	HostAsk     *HostKeyAsk      `json:"hostAsk,omitempty"` // SFTP: an unknown server key waiting for the user's trust
	Referer     string           `json:"referer,omitempty"`
	Limit       int64            `json:"limit,omitempty"` // download speed cap, bytes per second; 0 = none
	UserAgent   string           `json:"userAgent,omitempty"`
	Browser     string           `json:"browser,omitempty"`     // exe of the browser that handed it over; its pages open there
	Private     bool             `json:"-"`                     // from a private window: never saved, gone after a restart
	CookieStore string           `json:"cookieStore,omitempty"` // that browser's cookie store (container) it came from; resolving starts with its cookies
	Dir         string           `json:"dir"`
	Filename    string           `json:"filename"`
	Replace     string           `json:"replace,omitempty"`    // the existing file (full path) the user chose to replace when adding: the finished file takes its name; any other name that is taken is numbered
	RemoteName  string           `json:"remoteName,omitempty"` // name the server reports; must match across links
	Size        int64            `json:"size"`
	RangeOK     bool             `json:"rangeOk"`
	Version     Version          `json:"version,omitzero"` // the file's version on the server; every chunk must come from it
	Probed      bool             `json:"probed"`
	Stuck       bool             `json:"stuck,omitempty"` // paused because no connection could reach the file
	VPN         paths.Mode       `json:"vpn,omitempty"`
	WaitVPN     bool             `json:"waitVpn,omitempty"`   // paused because no tunnel is up under VPN only
	WaitDrive   string           `json:"waitDrive,omitempty"` // paused because this drive (its root) is gone; resumes once it is back
	Allocated   bool             `json:"allocated"`
	MovePart    string           `json:"movePart,omitempty"`   // owned target copy of the .part during a move
	RenamePart  string           `json:"renamePart,omitempty"` // where a same-volume rename is about to put the .part: owns nothing until the old path is gone
	SHA256      string           `json:"sha256,omitempty"`
	MD5         string           `json:"md5,omitempty"`
	HashResult  string           `json:"hashResult,omitempty"` // "match", or why the checksums don't match the finished file
	Status      Status           `json:"status"`
	Error       string           `json:"error,omitempty"`
	Links       map[string]*Link `json:"links"`
	Remaining   []Range          `json:"remaining,omitempty"`
	Added       time.Time        `json:"added"`
	Finished    time.Time        `json:"finished,omitzero"`
	Active      float64          `json:"active,omitempty"`    // seconds spent running, not queued or paused: the finished average speed is over this
	Folder      *Folder          `json:"folder,omitempty"`    // Download as folder; nil when never asked for
	Mirrors     []Mirror         `json:"mirrors,omitempty"`   // the file's sources, URL among them; nil for one source
	MetaSize    int64            `json:"metaSize,omitempty"`  // the size a Metalink gives; every mirror must match it
	Group       string           `json:"group,omitempty"`     // the files of one Metalink share it, and the parts of a split archive
	GroupName   string           `json:"groupName,omitempty"` // the Metalink's name, or the split archive's
	Log         []Event          `json:"log,omitempty"`       // the activity log, oldest first, at most maxEvents

	SingleMirror bool `json:"singleMirror,omitempty"` // use only URL for the lifetime of the partial file

	plainCookies bool // read with a cookie saved readable, before encryption
}

// Iface is an interface the engine currently allows downloads to use.
type Iface struct {
	ID     string
	Gen    int          // a new stack on the same path has a different generation
	Client *http.Client // probes with it: on a dual-stack interface it races IPv6 against IPv4
	// Clients that connect over one family each ("IPv4", "IPv6"), so a link's
	// chunks keep to the family its probe got; nil without IPv6.
	ByFamily map[string]*http.Client
	Conns    int
	Seed     float64 // bytes per second one connection managed before (0 unknown): the first split uses it until the live speed shows
	// Dial opens this path's connections, as Client does for HTTP; FTP and SFTP use it.
	Dial func(ctx context.Context, network, addr string) (net.Conn, error)
}

// clientFor is the client for link l's requests: its family's, else Client.
func (ifc Iface) clientFor(l Link) *http.Client {
	if c := ifc.ByFamily[l.Family]; c != nil {
		return c
	}
	return ifc.Client
}

// Env is the engine as a download sees it. Paths answers for a VPN mode:
// tunnels count as interfaces of their own.
type Env interface {
	Paths(paths.Mode) []Iface // the main path first
	ETAWindow() time.Duration
	// ArchiveKeeping is the archiveKeeping setting: what a Download as folder
	// does with its archive when none is chosen for it. Called under the
	// download's lock, so it takes none the engine holds while calling in.
	ArchiveKeeping() string
	SFTPStore() *SFTPStore
	RequestResolve(id, ifaceID, pageURL, browser string)
	Changed(d *Download)
	// Save writes d's state to disk at once, for what must be saved before
	// it happens: bytes recorded as freed before they are, say.
	Save(d *Download) error
	Finished(d *Download)
}

type ifaceRun struct {
	backoff backoff
	active  int
	bytes   atomic.Int64
	ewma    rate.EWMA
	seed    float64 // Iface.Seed, set each tick
}

type pauseError struct {
	msg   string
	stuck bool   // no connection can reach the file
	drive string // the drive it waits for (State.WaitDrive)
}

func (e *pauseError) Error() string { return e.msg }

// extractError ends a run of a Download as folder whose extraction failed,
// as opposed to the download itself.
type extractError struct{ err error }

func (e *extractError) Error() string { return e.err.Error() }
func (e *extractError) Unwrap() error { return e.err }

type Download struct {
	env Env
	mu  sync.Mutex
	st  State

	resolveAgain map[string]func() bool // extra paths waiting for another start, in memory only

	renameFails  int       // keepPart failures in a row
	driveChecked time.Time // DriveBack's last look for the drive
	durable      []Range   // the plan's Remaining at the last flush: what State saves while running
	renameNext   time.Time // no new try before this
	runStart     time.Time // when the run under way began, for State.Active
	running      bool
	retrying     bool // every link waited to retry, and none is ready since (Retrying)
	checking     bool // a finished file is being checked against new checksums
	cancel       context.CancelFunc
	done         chan struct{}
	stopAs       Status
	fatal        chan error
	wake         chan struct{} // something the loop waits on happened: tick now, not at the next tick
	wg           sync.WaitGroup

	file    *os.File
	plan    *plan      // nil unless running with the file open
	fold    *folderRun // extracting, in Download as folder
	pace    meter      // how fast it extracts, for the time left
	parked  *folderRun // extraction kept with its .part open while stopped, to go on where it was
	set     *Set       // the split archive it is a part of, which extracts it
	moving  bool       // copying the folder and the .part to another drive
	mvmu    sync.Mutex // held while the folder and the .part move; taken before mu
	xmu     sync.Mutex // held while Entries are extracted and freed; taken before mu
	workers map[*worker]struct{}
	keys    keyCache // parsed SFTP key files by login, so the workers parse each once
	ifs     map[string]*ifaceRun
	probing map[string]*probeFlight

	meter    rate.Meter
	total    rate.EWMA
	speed    float64
	eta      rate.ETA
	lastTick time.Time
	lastSave time.Time
	lastDisk time.Time

	writeNs   atomic.Int64 // time the workers spent in WriteAt
	lastWrite int64
	diskLoad  float64 // smoothed share of the connections' time spent writing
	diskBound bool

	limit *rate.Shaper // st.Limit, over all its connections

	seen map[string]string // what the last summary showed, for the activity log; nil until the first

	rev    atomic.Uint64 // bumped by changed(), for the kept Summary
	sum    Summary       // the Summary of a finished download, while sumKey still holds
	sumKey sumKey
	sumOK  bool
}

func New(env Env, st State) *Download {
	if f := st.Folder; f != nil && f.MovePart != "" {
		folder := *f
		if st.MovePart == "" {
			st.MovePart = folder.MovePart
		}
		folder.MovePart = ""
		st.Folder = &folder
	}
	if st.Links == nil {
		st.Links = map[string]*Link{}
	}
	for _, l := range st.Links {
		l.restored()
	}
	st.Limit = max(st.Limit, 0)
	d := &Download{env: env, st: st, limit: rate.NewShaper(), wake: make(chan struct{}, 1)} // made once: a kick may come while a run starts
	d.restoreDiscardedArchive()
	if d.st.Status != StatusCompleted && d.needsMirrorCheckLocked() && !d.canCheckMirrorsLocked() {
		// Old states could already contain bytes from different mirrors.
		// Refetch a regular file from the source; an extraction may already
		// have used the old bytes and is stopped by tick instead.
		if !st.Allocated || !d.folderOnLocked() {
			if st.Allocated {
				d.st.Probed, d.st.Version = false, Version{}
				d.st.Remaining = []Range{{0, st.Size}}
				d.st.Links = map[string]*Link{}
			}
			d.pinMirrorLocked()
		}
	}
	d.limit.SetLimits(0, st.Limit)
	return d
}

// SetLimit caps the download's speed, in bytes per second; 0 is none.
func (d *Download) SetLimit(bps int64) {
	bps = max(bps, 0)
	d.mu.Lock()
	d.st.Limit = bps
	d.mu.Unlock()
	d.limit.SetLimits(0, bps)
	d.changed()
}

func (d *Download) ID() string { return d.st.ID }

func (d *Download) Status() Status {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.st.Status
}

func (d *Download) Running() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.running
}

// State returns a copy suitable for saving.
// Browser is the exe of the browser that handed the download over ("" if none).
// CookieStore is the browser's cookie store the download came from ("" = unknown).
func (d *Download) CookieStore() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.st.CookieStore
}

func (d *Download) Browser() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.st.Browser
}

// Group is the group the download belongs to ("" for none), without building a Summary.
func (d *Download) Group() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	g, _ := d.groupLocked()
	return g
}

// SourceURL is the link the download was added from.
func (d *Download) SourceURL() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.st.URL
}

func (d *Download) State() State {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.durableRemainingLocked()
	st := d.st
	st.Links = make(map[string]*Link, len(d.st.Links))
	for k, l := range d.st.Links {
		c := *l
		st.Links[k] = &c
	}
	st.Remaining = append([]Range(nil), d.st.Remaining...)
	st.Folder = d.st.Folder.clone()
	st.Mirrors = slices.Clone(d.st.Mirrors)
	st.Log = slices.Clone(d.st.Log)
	return st
}

// syncFile is the disk flush; a variable so a test can make it fail.
var syncFile = func(f *os.File) error { return f.Sync() }

// flush writes what the .part has in Windows' cache to the disk, then lets the
// saved state count those bytes as done (durable). Saved progress never runs
// ahead of the disk, so after a power loss the file and the state agree: what
// was only cached is fetched again.
func (d *Download) flush() {
	d.mu.Lock()
	f, plan := d.file, d.plan
	var snap []Range
	if plan != nil && plan.splittable {
		snap = plan.ranges()
	}
	d.mu.Unlock()
	if f == nil || snap == nil || syncFile(f) != nil {
		return
	}
	d.mu.Lock()
	if d.plan == plan {
		d.durable = snap
	}
	d.mu.Unlock()
}

// durableRemainingLocked is what State saves of a running download's
// Remaining: as of the last flush, never bytes only in the cache.
func (d *Download) durableRemainingLocked() {
	if d.plan != nil && d.plan.splittable && d.durable != nil {
		d.st.Remaining = d.durable
	}
}

func (d *Download) syncRemainingLocked() {
	if d.plan != nil && d.plan.splittable {
		d.st.Remaining = d.plan.ranges()
	}
}

// Start begins (or resumes) downloading.
func (d *Download) Start() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.running || d.st.Status == StatusCompleted {
		return
	}
	d.startLocked()
}

func (d *Download) startLocked() {
	ctx, cancel := context.WithCancel(context.Background())
	d.running, d.cancel, d.done, d.stopAs = true, cancel, make(chan struct{}), ""
	d.durable = nil
	d.fatal = make(chan error, 1)
	d.st.Status, d.st.Error = StatusRunning, ""
	if d.st.Folder != nil {
		d.st.Folder.ExtractFailed = false
	}
	d.workers, d.ifs, d.probing = map[*worker]struct{}{}, map[string]*ifaceRun{}, map[string]*probeFlight{}
	d.meter = rate.Meter{Window: d.env.ETAWindow()}
	d.total, d.speed, d.eta = rate.EWMA{}, 0, rate.ETA{}
	d.writeNs.Store(0)
	d.lastWrite, d.diskLoad, d.diskBound = 0, 0, false
	d.lastTick = time.Now()
	d.runStart = d.lastTick
	for _, l := range d.st.Links {
		l.resume(d.st.Stuck)
	}
	d.st.Stuck, d.st.WaitVPN, d.st.WaitDrive = false, false, ""
	go func() {
		defer cancel() // whichever way the run ends, nothing of it lingers
		d.run(ctx)
	}()
}

// Stop halts a running download and leaves it in the given status (paused or queued).
func (d *Download) Stop(as Status) {
	d.mu.Lock()
	if !d.running {
		if d.st.Status == StatusQueued || d.st.Status == StatusPaused || d.st.Status == StatusFailed {
			d.st.Status = as
		}
		d.mu.Unlock()
		return
	}
	d.stopAs = as
	cancel, done := d.cancel, d.done
	d.mu.Unlock()
	cancel()
	<-done
}

// SetResolved stores a link the browser fetched through the given interface.
func (d *Download) SetResolved(ifaceID, url, cookie, referer string) {
	d.mu.Lock()
	d.setResolvedLocked(ifaceID, url, cookie, referer)
	d.mu.Unlock()
	d.changed()
	d.kick()
}

func (d *Download) setResolvedLocked(ifaceID, url, cookie, referer string) {
	l := d.st.Links[ifaceID]
	if d.st.SingleMirror && url != d.st.URL {
		if l != nil {
			l.resolveFailed("the download is pinned to its original mirror")
		}
		return
	}
	if l == nil {
		l = &Link{}
		d.st.Links[ifaceID] = l
	}
	l.resolved(url, cookie, referer)
}

func (d *Download) ResolveFailed(ifaceID, msg string) {
	d.mu.Lock()
	if l := d.st.Links[ifaceID]; l != nil {
		l.resolveFailed(msg)
	}
	d.mu.Unlock()
	d.changed()
	d.kick()
}

// ResolveRun identifies the download run that asked for a resolve.
func (d *Download) ResolveRun() <-chan struct{} {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.done
}

// FinishExtraResolve checks that the original download run still wants the
// result before allowing it to affect the tunnel. A retry leaves the saved
// link untouched and asks again when the path returns.
func (d *Download) FinishExtraResolve(ifaceID string, run <-chan struct{}, url, cookie, referer, why string, failed bool, outcome func() bool, wanted func() bool) {
	d.mu.Lock()
	l := d.st.Links[ifaceID]
	if l == nil || l.Status != LinkResolving {
		d.mu.Unlock()
		return
	}
	if d.running && d.done == run && d.stopAs == "" && d.st.VPN != paths.Off && outcome() {
		if d.resolveAgain == nil {
			d.resolveAgain = make(map[string]func() bool)
		}
		d.resolveAgain[ifaceID] = wanted
		d.mu.Unlock()
		return
	}
	if failed {
		l.resolveFailed(why)
	} else {
		d.setResolvedLocked(ifaceID, url, cookie, referer)
	}
	d.mu.Unlock()
	d.changed()
}

// RetryLink gives a failed or mismatched interface another chance. stopped:
// the download had stopped by itself (failed, or paused with a reason), so the
// caller resumes it too; a Retry that waits for a Resume click looks broken.
func (d *Download) RetryLink(ifaceID string) (stopped bool) {
	d.mu.Lock()
	if l := d.st.Links[ifaceID]; l != nil {
		l.retry()
	}
	stopped = !d.running && (d.st.Status == StatusFailed || d.st.Status == StatusPaused && d.st.Error != "")
	d.mu.Unlock()
	d.changed()
	return stopped
}

// SetPageURL sets the landing page and retries interfaces that were waiting for one.
// A fresh link to the file works as a landing page too: the browser fetches
// it like one. A download paused because nothing could reach the file goes
// back in the queue, so the new page gets used without another click.
func (d *Download) SetPageURL(u string) {
	d.mu.Lock()
	d.st.PageURL = strings.TrimSpace(u)
	wake := false
	if d.st.PageURL != "" {
		for _, l := range d.st.Links {
			l.pageKnown()
		}
		wake = d.st.Stuck && d.st.Status == StatusPaused
	}
	d.mu.Unlock()
	if wake {
		d.Resume()
	}
	d.changed()
}

func (d *Download) partPath() string { return filepath.Join(d.st.Dir, d.st.Filename+partSuffix) }

// Path is where the unfinished data lives, or the final file once completed.
// For a Download as folder it is the output folder once it is named.
func (d *Download) Path() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if f := d.st.Folder; f != nil && f.On && f.Out != "" {
		return f.Out
	}
	if d.st.Status == StatusCompleted {
		return filepath.Join(d.st.Dir, d.st.Filename)
	}
	return d.partPath()
}

func (d *Download) run(ctx context.Context) {
	// A panic in a step fails this download only (guard); one while d.mu is held leaves it hanging instead.
	lctx, stopLoop := context.WithCancel(ctx) // for what the loop starts; ctx itself still serves complete
	// A move asked for: before anything is open. Its own errors are its row's; a panic ends the run.
	err := guard.Call("moving the download", func() error { return d.relocate(ctx) })
	if !errors.Is(err, guard.ErrInternal) {
		err = guard.Call("the download loop", func() error { return d.loop(lctx) })
	}
	stopLoop()
	d.mu.Lock()
	for w := range d.workers {
		w.cancel()
	}
	d.mu.Unlock()
	d.wg.Wait()
	d.mu.Lock()
	// Paused or queued, not failed: a large Entry under way waits as it is,
	// so the bytes freed of it needn't be fetched again.
	keep := err != nil && (d.stopAs != "" || errors.As(err, new(*pauseError)))
	d.mu.Unlock()
	guard.Call("stopping the extraction", func() error { d.stopFolder(keep); return nil })

	if err == nil {
		err = guard.Call("finishing the download", func() error { return d.complete(ctx) })
	}

	d.mu.Lock()
	d.st.Active += time.Since(d.runStart).Seconds()
	d.durableRemainingLocked()
	checkpoint := d.st.Remaining // the last flushed ranges: what the file surely holds
	d.syncRemainingLocked()
	d.durable = nil // the workers have stopped: the plan's Remaining is what the file holds once synced below
	if d.file != nil {
		ok := syncFile(d.file) == nil // a clean stop: what the saved state records is on disk
		if d.parked != nil {
			d.parked.file = d.file // the parked extraction reads it
		} else if d.file.Close() != nil {
			ok = false
		}
		if !ok && d.plan != nil && d.plan.splittable {
			d.st.Remaining = checkpoint // the flush failed: fetch again what it would have saved
		}
		d.file = nil
	}
	if err == nil && d.st.Size < 0 && d.plan != nil {
		d.st.Size = d.plan.size // unknown until the response ended
	}
	d.plan = nil
	var pe *pauseError
	finished := false
	if err == nil {
		d.stopAs = "" // it finished meanwhile: complete, whatever it was stopped for
	}
	switch {
	case d.stopAs == stopRestart:
		// Stopped only to start again, keeping its Slot: the queue sees it running throughout.
		old := d.done
		d.startLocked()
		close(old)
		d.mu.Unlock()
		d.changed()
		return
	case d.stopAs != "":
		d.st.Status = d.stopAs
	case errors.As(err, &pe):
		d.st.Status, d.st.Error, d.st.Stuck, d.st.WaitDrive = StatusPaused, pe.msg, pe.stuck, pe.drive
	case err != nil:
		d.st.Status, d.st.Error, finished = StatusFailed, UserText(err), true
		log.Printf("download %s failed: %v", d.st.ID, err)
		if xe := new(extractError); errors.As(err, &xe) && d.st.Folder != nil {
			d.st.Folder.ExtractFailed = true
		}
	default:
		d.recordCompletedLocked()
		finished = true
	}
	d.speed = 0
	d.eta.Clear()
	d.running = false
	close(d.done)
	d.mu.Unlock()

	d.changed()
	if finished {
		d.env.Finished(d)
	}
}

func (d *Download) recordCompletedLocked() {
	d.st.Status, d.st.Finished, d.st.Remaining, d.st.Error = StatusCompleted, time.Now(), nil, ""
	if d.st.Folder != nil {
		d.st.Folder.ArchiveDiscardReady = false
	}
	// Nothing left to resume: the site's cookies and the login needn't stay on disk.
	d.st.Cookie, d.st.Login = "", ""
	for _, l := range d.st.Links {
		l.Cookie, l.Login = "", ""
	}
}

// kick has the loop tick now. A probe's answer, a resolver's link or a worker
// that ended would otherwise wait for the next tick before the next step.
func (d *Download) kick() {
	select {
	case d.wake <- struct{}{}:
	default:
	}
}

func (d *Download) loop(ctx context.Context) error {
	t := time.NewTicker(tickEvery)
	defer t.Stop()
	for {
		select {
		case err := <-d.fatal: // first: a worker's fatal error must not lose to a new claim or the completion check
			return err
		default:
		}
		fin, err := d.tick(ctx)
		if err != nil || fin {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-d.fatal:
			return err
		case <-d.wake:
		case <-t.C:
		}
	}
}

func (d *Download) tick(ctx context.Context) (bool, error) {
	usable := d.env.Paths(d.VPN())
	mainID := mainOf(usable)
	now := time.Now()
	changed, flush := false, false

	d.mu.Lock()
	defer func() {
		d.mu.Unlock()
		if flush {
			d.flush()
		}
		if changed {
			d.changed()
		}
	}()
	if d.needsMirrorCheckLocked() && !d.canCheckMirrorsLocked() {
		return false, errUnverifiedMirrors
	}

	byID := map[string]Iface{}
	for _, ifc := range usable {
		byID[ifc.ID] = ifc
	}
	if d.retireExtraProbesLocked(byID) {
		changed = true
	}
	for _, ifc := range usable {
		d.ifRun(ifc.ID).backoff.conns = ifc.Conns
		l := d.st.Links[ifc.ID]
		if l == nil {
			l = d.newLinkLocked(ifc.ID, ifc.ID == mainID)
			d.st.Links[ifc.ID] = l
			changed = true
		}
		l.wake(now)
		if d.resolveAgain[ifc.ID] != nil && !d.mainOnlyLocked(ifc.ID, mainID) {
			delete(d.resolveAgain, ifc.ID)
			if l.Status == LinkResolving {
				d.requestResolveLocked(ifc.ID)
			}
		}
		if l.Status != LinkPending || d.probing[ifc.ID] != nil {
			continue
		}
		if d.mainOnlyLocked(ifc.ID, mainID) {
			continue // don't touch the others
		}
		if d.pageGuessLocked(ifc.ID, mainID, l, byID) {
			continue // the main interface's answer says whether the source link is a page
		}
		pctx, cancel := context.WithCancel(ctx)
		flight := &probeFlight{gen: ifc.Gen, cancel: cancel}
		d.probing[ifc.ID] = flight
		l.probing()
		d.wg.Add(1)
		go func(l Link) { // l is copied now: the tick goes on changing the original
			defer d.wg.Done()
			defer cancel()
			d.probe(pctx, ifc, l, flight)
		}(*l)
	}
	d.decidePageHitsLocked(byID, mainID)
	d.settleHeldLocked(byID, mainID)
	if d.nothingLeftLocked(byID, mainID) {
		if d.allMismatchedLocked(byID, mainID) {
			return false, errChanged // resuming can't help: the file isn't there any more
		}
		msg := "Paused: no connection can reach the file; resume to try them again"
		for _, l := range d.st.Links {
			if l.Status == LinkNeedsPage {
				msg = "Paused: no connection can reach the file; enter the landing page under Details, then resume"
			}
		}
		return false, &pauseError{msg: msg, stuck: true}
	}

	if !d.st.Probed {
		return false, nil
	}
	if d.file == nil {
		if err := d.openFileLocked(); err != nil {
			return false, err
		}
		changed = true
	}
	d.startFolderLocked() // before any claim, so the archive's tail comes first

	for w := range d.workers {
		l := d.st.Links[w.iface]
		ifc, ok := byID[w.iface]
		if !ok || (paths.TunnelSlotOf(w.iface) > 1 && ifc.Gen != w.gen) ||
			l == nil || l.Status != LinkReady || l.URL != w.link.URL {
			w.cancel()
		}
	}

	d.trimLocked(byID)

	starved := false
	for _, ifc := range usable {
		l := d.st.Links[ifc.ID]
		if l.Status != LinkReady || !d.plan.splittable && ifc.ID != mainID {
			continue
		}
		ir := d.ifRun(ifc.ID)
		ir.seed = ifc.Seed
		ir.backoff.recover(now)
		if !ir.backoff.mayOpen(now) {
			continue
		}
		for ir.active < ir.backoff.target() {
			seg := d.claimLocked(ifc.ID)
			if seg == nil {
				// A line with nothing to do while bytes are still missing: the end. Not a plan that
				// cannot split (one request for the whole file) or one swept by a single connection.
				starved = d.plan.splittable && d.plan.sweeper == nil && d.plan.remaining() > 0
				break
			}
			d.spawnLocked(ctx, ifc, *l, seg)
		}
	}

	d.statsLocked(now)
	if starved {
		d.cutStalledLocked(now)
	}

	if now.Sub(d.lastSave) >= 5*time.Second {
		d.lastSave = now
		changed, flush = true, true
	}
	if now.Sub(d.lastDisk) >= 30*time.Second {
		d.lastDisk = now
		// Automatic keeping the archive frees it instead (Extraction.mayFree).
		if free, err := freeSpace(d.st.Dir); err == nil && free < diskReserve && d.remainingLocked() > 0 && !d.keptByAutoLocked() {
			return false, &pauseError{msg: fmt.Sprintf("Paused: %s is almost full (%s free)", driveName(d.st.Dir), human(free))}
		}
	}

	// A Download as folder holds its Slot until the last Entry is checked.
	return d.plan.remaining() == 0 && len(d.workers) == 0 && d.folderSettledLocked(), nil
}

// nothingLeftLocked: every link the download could use has been given up on,
// so it would sit at 0 B/s forever.
func (d *Download) nothingLeftLocked(usable map[string]Iface, mainID string) bool {
	if len(d.workers) > 0 || len(d.probing) > 0 {
		return false
	}
	for id, wanted := range d.resolveAgain {
		if l := d.st.Links[id]; l != nil && l.Status == LinkResolving && d.st.VPN != paths.Off &&
			!d.mainOnlyLocked(id, mainID) && wanted() {
			return false
		}
	}
	seen := false
	for id := range usable {
		if d.mainOnlyLocked(id, mainID) {
			continue
		}
		if l := d.st.Links[id]; l == nil || !l.stuck() {
			return false
		}
		seen = true
	}
	return seen
}

// mainOf is the main path of paths as Env.Paths orders them.
func mainOf(paths []Iface) string {
	if len(paths) == 0 {
		return ""
	}
	return paths[0].ID
}

// pageGuessLocked: the source link is probed on the main interface first. If it
// is a landing page, the other interfaces would get the same page, N requests
// for nothing. If it is the file, they probe right after.
func (d *Download) pageGuessLocked(id, mainID string, l *Link, usable map[string]Iface) bool {
	if id == mainID || l.URL != d.st.URL || d.st.Probed || d.st.PageURL != "" || d.mirrorLocked(l.URL) != nil || SchemeOf(l.URL) != SchemeHTTP {
		return false // only a web link can turn out to be a landing page
	}
	ml := d.st.Links[mainID]
	return d.mainMayAnswerLocked(usable, mainID) || (ml != nil && ml.pageHit) // a page hit is settled by decidePageHitsLocked
}

// mainOnlyLocked: without range support only the main interface is used.
func (d *Download) mainOnlyLocked(id, mainID string) bool {
	return d.st.Probed && !d.st.RangeOK && id != mainID
}

func (d *Download) ifRun(id string) *ifaceRun {
	ir := d.ifs[id]
	if ir == nil {
		ir = &ifaceRun{}
		d.ifs[id] = ir
	}
	return ir
}

func (d *Download) openFileLocked() error {
	if p := d.parked; p != nil && p.file != nil {
		d.file, p.file = p.file, nil
		d.plan = newPlan(d.st.Size, true, d.st.Remaining)
		return nil
	}
	if err := os.MkdirAll(d.st.Dir, 0o755); err != nil {
		if pe := drivePause(err, d.st.Dir, 0); pe != nil {
			return pe
		}
		return err
	}
	if d.st.Allocated && !d.folderOnLocked() {
		// Its .part was deleted (the drive is there: MkdirAll worked). Nothing
		// of it is left to keep, so it starts over instead of failing.
		if _, err := os.Stat(d.partPath()); errors.Is(err, fs.ErrNotExist) {
			log.Printf("download %s: starting over, its partial file is gone: %s", d.st.ID, d.partPath())
			d.st.Allocated, d.st.Remaining = false, nil
		}
	}
	pick := func() string {
		if d.st.Replace != "" && strings.EqualFold(d.st.Replace, filepath.Join(d.st.Dir, d.st.Filename)) {
			d.st.Filename = uniqueName(d.st.Dir, d.st.Filename, partSuffix) // the file is to be replaced: only the .part must be free
		} else {
			d.st.Filename = uniqueName(d.st.Dir, d.st.Filename, "", partSuffix)
		}
		return d.st.Filename
	}
	// A .part this download does not own yet is created exclusively: whatever is there is not ours.
	create := func() (*os.File, error) {
		pick()
		f, name, err := createExclusive(d.st.Dir, d.st.Filename, partSuffix, pick)
		d.st.Filename = name
		return f, err
	}
	path := d.partPath()

	if !d.st.RangeOK {
		// No resume without ranges: every attempt starts from byte 0.
		var f *os.File
		var err error
		if d.st.Allocated {
			f, err = os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o644)
		} else {
			f, err = create()
		}
		if pe := drivePause(err, d.st.Dir, d.st.Size); pe != nil {
			return pe
		}
		if err != nil {
			return err
		}
		if d.st.Size > 0 {
			if err := checkSpace(d.st.Dir, d.st.Size); err != nil {
				f.Close()
				return err
			}
		}
		d.file, d.st.Allocated = f, true
		d.plan = newPlan(d.st.Size, false, nil)
		return nil
	}

	if !d.st.Allocated {
		if err := checkSpace(d.st.Dir, d.st.Size); err != nil {
			return err
		}
		f, err := create()
		if pe := drivePause(err, d.st.Dir, d.st.Size); pe != nil {
			return pe
		}
		if err != nil {
			return err
		}
		// Sparse: setting the length is instant and nothing gets zero-filled.
		if err := winutil.SetSparse(f, true); err != nil {
			// FAT, exFAT, some shares: the length below may zero-fill, which takes a while.
			log.Printf("download %s: no sparse file in %s: %v", d.st.ID, d.st.Dir, err)
		}
		if err := f.Truncate(d.st.Size); err != nil {
			f.Close()
			return err
		}
		d.file, d.st.Allocated = f, true
		d.st.Remaining = []Range{{0, d.st.Size}}
	} else {
		f, err := os.OpenFile(path, os.O_RDWR, 0)
		if pe := drivePause(err, d.st.Dir, 0); pe != nil {
			return pe
		}
		if err != nil {
			return fmt.Errorf("partial file is gone: %w", err)
		}
		if fi, err := f.Stat(); err != nil || fi.Size() != d.st.Size {
			f.Close()
			return fmt.Errorf("partial file %s has the wrong size", path)
		}
		if err := checkSpace(d.st.Dir, d.remainingLocked()); err != nil {
			f.Close()
			return err
		}
		d.file = f
	}
	d.plan = newPlan(d.st.Size, true, d.st.Remaining)
	return nil
}

// freeSpace is winutil.FreeSpace; tests set it to say how much room there is.
var freeSpace = winutil.FreeSpace

// freeSpaceBelow: dir's drive has less than n bytes free, as far as is known.
func freeSpaceBelow(dir string, n int64) bool {
	free, err := freeSpace(dir)
	return err == nil && free < n
}

func checkSpace(dir string, need int64) error {
	free, err := freeSpace(dir)
	if err != nil {
		return nil
	}
	// Not need+diskReserve: a size near 2^63 would overflow and pass.
	if free-diskReserve < need {
		return &pauseError{msg: fmt.Sprintf("Paused: not enough space on %s (needs %s, plus %s kept free; %s free)", driveName(dir), human(need), human(diskReserve), human(free))}
	}
	return nil
}

func (d *Download) remainingLocked() int64 {
	if d.plan != nil {
		return d.plan.remaining()
	}
	var n int64
	for _, r := range d.st.Remaining {
		n += r.End - r.Start
	}
	return n
}

func (d *Download) doneLocked() int64 {
	switch {
	case d.st.Status == StatusCompleted:
		return d.st.Size
	case !d.st.Allocated:
		return 0
	case d.plan != nil:
		return d.plan.done()
	case !d.st.RangeOK:
		return 0 // the next attempt starts over
	}
	return d.st.Size - d.remainingLocked()
}

// endStall is how long a connection may send nothing while a line has no
// work left to do: its chunk is then fetched by that line instead of after the
// stall timeout. A line whose bytes still trickle is not cut.
const endStall = 4 * time.Second

// cutStalledLocked cancels the connections that have sent nothing for endStall:
// run() puts their chunks back and the wake lets the idle line claim them.
func (d *Download) cutStalledLocked(now time.Time) {
	if d.limit.Limited() {
		return // a read waits in the limiter for as long as the limit says: that is not a stall
	}
	for w := range d.workers {
		// Only a request that sent bytes and then went quiet: a server that is slow to begin would be cut over and over.
		if !w.closing && w.bytes.Load() > w.reqMark && now.Sub(w.lastMove) >= endStall {
			w.cancel()
		}
	}
}

func (d *Download) statsLocked(now time.Time) {
	dt := now.Sub(d.lastTick)
	if dt < min(100*time.Millisecond, tickEvery/2) { // a woken tick between two timed ones: the speeds wait for the next
		return
	}
	d.lastTick = now
	for w := range d.workers {
		w.speed = w.ewma.Update(w.bytes.Load(), dt)
		if b := w.bytes.Load(); b != w.lastBytes {
			w.lastBytes, w.lastMove = b, now
		}
	}
	for _, ir := range d.ifs {
		ir.ewma.Update(ir.bytes.Load(), dt)
	}
	d.plan.prune()
	// Writing for more than half the connections' time: the disk is the limit, not the network.
	w := d.writeNs.Load()
	d.diskLoad += 0.3 * (float64(w-d.lastWrite)/float64(dt)/float64(max(1, len(d.workers))) - d.diskLoad)
	d.lastWrite, d.diskBound = w, d.diskLoad > 0.5

	done := d.doneLocked()
	d.meter.Add(now, done)
	d.speed = d.total.Update(done, dt)
	// The estimate uses the long window.
	if d.st.Size > 0 {
		d.eta.Update(now, d.st.Size-done, d.meter.Rate())
	} else {
		d.eta.Update(now, -1, 0)
	}
}
