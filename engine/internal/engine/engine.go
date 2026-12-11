// Package engine ties everything together: interfaces, downloads, the queue,
// persistence and the API that the extension (and later a GUI) talk to.
package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/anacrolix/torrent/storage"
	"golang.org/x/sys/windows"

	"downloadmanagersquared/engine/internal/atomicfile"
	"downloadmanagersquared/engine/internal/download"
	"downloadmanagersquared/engine/internal/ipc"
	"downloadmanagersquared/engine/internal/logprivacy"
	"downloadmanagersquared/engine/internal/paths"
	"downloadmanagersquared/engine/internal/portmap"
	"downloadmanagersquared/engine/internal/queue"
	"downloadmanagersquared/engine/internal/rate"
	"downloadmanagersquared/engine/internal/resolver"
	"downloadmanagersquared/engine/internal/torrent"
	"downloadmanagersquared/engine/internal/vpn"
	"downloadmanagersquared/engine/internal/winutil"
)

var ErrAlreadyRunning = errors.New("engine already running")

// Version is the release, set at build time from the git tag (build.ps1 -Version).
var Version = "dev"

const defaultUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:140.0) Gecko/20100101 Firefox/140.0"

type Engine struct {
	dir string
	ln  net.Listener
	// One torrent session per VPN mode: a session's sockets are only the paths
	// its mode allows, so a VPN-only torrent has no bare socket to leak through.
	sessions  map[paths.Mode]*torrent.Session
	queue     *queue.Queue
	setsMu    sync.Mutex
	sets      map[string]*download.Set // split archives, by key
	groupSaid map[string]bool          // groups whose end has been notified (Finished); under mu

	// The VPN notice (noticeVPN), under mu: a tunnel has been up since the
	// engine started, and downloads stopped for the VPN after that.
	torrentTunnelSeenUp, httpTunnelSeenUp, vpnDown bool
	tails                                          map[string]string // the id of the part each set had start first last tick, for its end (syncSets)

	// A settings save commits, propagates and broadcasts under settingsMu, so
	// saves publish in commit order. afterCommit is a test seam, nil otherwise.
	settingsMu  sync.Mutex
	afterCommit func()
	// The file is written outside mu (commitSettings). settingsGen, under mu,
	// counts changes made in memory under mu alone (interface and tunnel
	// colours): a commit that finds it moved builds its settings again.
	// settingsDirty: memory holds what the file doesn't, saved by the tick.
	settingsGen   uint64
	settingsDirty atomic.Bool
	settingsFails int          // flushes failed in a row, under settingsMu
	settingsShut  bool         // under settingsMu: Shutdown saved for the last time, a later commit is refused
	beforeSave    func() error // test seam: runs before each settings write, nil otherwise

	refreshMu sync.Mutex // one interface refresh at a time (listInterfaces)
	vpnTickMu sync.Mutex // capture and apply interface snapshots in order

	// addTorrent's scan for an info hash and insert, one step. Held with no lock but the queue's inside.
	torrentAdd sync.Mutex

	mu        sync.Mutex
	settings  Settings
	ifaces    map[string]*ifaceEntry
	global    *rate.Shaper // the limits across every interface: each one's shaper is under it
	clients   map[*ipc.Conn]*client
	clientSeq int64
	resolves  map[string]resolveReq // waiting for an extension to pick them up
	learning  map[string]*ipc.Conn  // download id -> the extension recording its recipe (Record recipe)
	held      []*heldAdd            // downloads waiting for the user's answer (asks.go), oldest first
	// The engine's own resolver for Chromium downloads (ownresolver.go): nil
	// without a Chromium. ownLearning are the ids it records a recipe for.
	own         ownResolver
	ownLearning map[string]bool
	recipes     *resolver.Recipes          // every browser's, see recipes.go
	stepBacks   *stepBacks                 // every browser's too
	bases       *speedBases                // what each connection manages alone, kept in the data folder
	pageInfos   map[string][]chan pageInfo // download id -> the resolves waiting for its browser's pageInfo
	started     map[string]time.Time       // browsers started for a resolve, by exe, so not twice at once
	ipv6Only    []string                   // adapters with only IPv6, left out while IPv6 is off: Settings hints at them
	dropsWiFi   bool                       // Windows drops Wi-Fi while another line is up: Settings hints at it (dropsWiFi)
	userAgent   string                     // the browser's, from its latest hello; not saved
	browser     string                     // the browser's exe, from its latest hello; not saved

	// Also under mu.
	window       Window // the Downloads window; nil until SetWindow
	windowFailed bool   // its Open has failed (logged once)

	// pickFolder shows Windows' folder picker (winutil.PickFolder); set once,
	// before the engine runs (tests replace it).
	pickFolder func(owner uintptr, start, title string) (string, bool)

	cum      float64 // bytes moved since start, integrated from speed (for the global ETA)
	meter    rate.Meter
	eta      rate.ETA
	snapshot StateEvent

	updates *updateState

	mapPort   func(ctx context.Context, gw portmap.Gateway, port int, lifetime time.Duration) (time.Duration, error)
	unmapPort func(ctx context.Context, gw portmap.Gateway, port int) error
	vpn       *vpn.Tunnels
	sftp      *download.SFTPStore

	// unclean: the engine last stopped without Shutdown (a crash, a power
	// cut), so what it saved may be behind what was on disk.
	unclean bool
	// openedAt and resuming: the entries that started running in the first
	// resumeWindow after start, in order (store.go noteResuming).
	resumeMu sync.Mutex // not e.mu: the entries' own locks are taken under it
	openedAt time.Time
	resuming []string
	pieces   storage.PieceCompletion // the torrents' pieces complete, kept between runs; nil if it can't be opened

	quit     chan struct{}
	ctx      context.Context // ends with Shutdown: what waits on a router or the network stops with it
	stop     context.CancelFunc
	maps     sync.WaitGroup // mapPorts, for Shutdown
	quitOnce sync.Once
	running  atomic.Bool // Run was called
	// A client said unwatch: the next tick sends the badge again even if it is
	// the one last sent, as that client's own may be a state older.
	badgeStale atomic.Bool
	// A call that changed the list asks for a state push soon (requestPush):
	// the tick stays, but a click's result doesn't wait for it.
	pushReq     chan struct{}
	schedReq    chan struct{} // a download was added: start it now, not at the next tick
	pushPending atomic.Bool
	keeping     atomic.Value  // the archiveKeeping setting, a string, for ArchiveKeeping
	ran         chan struct{} // closed when Run returns
	quitReq     chan struct{} // closed when a client asks the engine to quit
	reqOnce     sync.Once
}

// New claims the pipe (proving this is the only engine of this user) and loads
// saved state. It is ErrAlreadyRunning only when another engine answers on the
// pipe; any other failure to open it is an error of its own.
func New() (*Engine, error) {
	ln, err := ipc.Listen()
	if err != nil {
		if c, derr := ipc.Dial(2 * time.Second); derr == nil {
			c.Close()
			return nil, ErrAlreadyRunning
		}
		return nil, fmt.Errorf("could not open the engine's pipe: %w", err)
	}
	dir, err := DataDir()
	if err != nil {
		ln.Close()
		return nil, err
	}
	e, err := open(dir, ln)
	if err != nil {
		ln.Close()
		return nil, err
	}
	e.startOwnResolver()
	e.refreshInterfaces()
	e.updateSnapshot(0)
	return e, nil
}

// DataDir is where the engine keeps the user's settings, state and log:
// %APPDATA%\downloadmanagersquared.
func DataDir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "downloadmanagersquared"), nil
}

// Open loads the engine kept in dir without claiming the pipe, so it runs
// beside an installed engine: its only clients are those of Dial. For checking
// the Downloads window by hand (cmd/dms-window-dev).
func Open(dir string) (*Engine, error) {
	e, err := open(dir, nil)
	if err != nil {
		return nil, err
	}
	e.refreshInterfaces()
	e.updateSnapshot(0)
	return e, nil
}

// Dial connects a client in this process, served the same as one on the pipe:
// the Downloads window's. Closing the returned end disconnects it.
func (e *Engine) Dial() net.Conn {
	ours, theirs := net.Pipe()
	go ipc.ServeConn(theirs, inProcess{e})
	return ours
}

// inProcess serves the Downloads window's connection: a page that may be
// compromised, so its hello is never trusted to name a program to start.
type inProcess struct{ *Engine }

func (h inProcess) Connected(c *ipc.Conn) {
	h.Engine.Connected(c)
	h.mu.Lock()
	h.clients[c].inProcess = true
	h.mu.Unlock()
}

// realSubdir makes path a plain folder: a junction or symlink there, which would
// send state writes and deletes elsewhere, is moved aside as <name>.link (or
// .link-2, ... when that is taken), else removed (the link, never its target).
// An error: it is still a link, and the engine must not use the folder.
func realSubdir(path string) error {
	isLink := func() bool {
		fi, err := os.Lstat(path)
		return err == nil && fi.Mode()&(fs.ModeSymlink|fs.ModeIrregular) != 0
	}
	if isLink() {
		aside := path + ".link"
		for i := 2; i <= 100; i++ {
			if _, err := os.Lstat(aside); errors.Is(err, fs.ErrNotExist) {
				break
			}
			aside = fmt.Sprintf("%s.link-%d", path, i)
		}
		log.Printf("%s is a link, not a folder: moved aside as %s", filepath.Base(path), filepath.Base(aside))
		if err := os.Rename(path, aside); err != nil {
			os.Remove(path)
		}
	}
	if isLink() {
		return fmt.Errorf("%s is a link to another folder and could not be moved aside: remove it, then start DMS² again", path)
	}
	os.MkdirAll(path, 0o755)
	return nil
}

// open loads the engine kept in dir, with no interfaces yet. ln may be nil.
func open(dir string, ln net.Listener) (*Engine, error) {
	addOwnDir(dir)
	ownerOnly(dir)
	for _, sub := range []string{"downloads", "torrents", "webview", "tunnels", "resolver-profile"} {
		if err := realSubdir(filepath.Join(dir, sub)); err != nil {
			removeOwnDir(dir)
			return nil, err
		}
	}
	atomicfile.RemoveStale(dir)
	settings, broken := loadSettings(filepath.Join(dir, "settings.json"))
	logprivacy.Set(logprivacy.Parse(settings.LogPrivacy))
	if broken {
		notify("Settings reset", "Settings couldn't be read and were reset; the old file is settings.json.broken.", nil)
	}
	ctx, stop := context.WithCancel(context.Background())
	e := &Engine{
		dir:  dir,
		sftp: download.OpenSFTPStore(filepath.Join(dir, "sftp.json")),
		pickFolder: func(owner uintptr, start, title string) (string, bool) {
			return winutil.PickFolder(windows.Handle(owner), start, title)
		},
		ln:          ln,
		settings:    settings,
		ifaces:      map[string]*ifaceEntry{},
		global:      rate.NewShaper(),
		clients:     map[*ipc.Conn]*client{},
		resolves:    map[string]resolveReq{},
		groupSaid:   map[string]bool{},
		learning:    map[string]*ipc.Conn{},
		ownLearning: map[string]bool{},
		pageInfos:   map[string][]chan pageInfo{},
		started:     map[string]time.Time{},
		mapPort:     portmap.Map,
		unmapPort:   portmap.Remove,
		quit:        make(chan struct{}),
		ctx:         ctx,
		stop:        stop,
		ran:         make(chan struct{}),
		quitReq:     make(chan struct{}),
		pushReq:     make(chan struct{}, 1),
		schedReq:    make(chan struct{}, 1),
	}
	e.updates = newUpdateState(dir, Version, updateAPI(), e.updateClient, e.requestPush)
	e.recipes = openRecipes(dir)
	e.stepBacks = openStepBacks(dir)
	e.bases = openSpeedBases(dir)
	e.keepingNow()
	if e.saveSettings(e.settings) != nil { // keeps the torrent port picked on the first start
		e.settingsDirty.Store(true) // the tick tries again
	}
	e.unclean = markRunning(dir)
	e.openedAt = time.Now()
	if pc, err := storage.NewBoltPieceCompletion(filepath.Join(dir, "torrents")); err != nil {
		log.Printf("keeping the torrents' pieces: %v; their data is checked at each start", err)
	} else {
		e.pieces = pc
	}
	e.sessions = map[paths.Mode]*torrent.Session{}
	// Alongside listens nowhere: the other two hold the torrent port on the
	// interfaces and in the tunnels.
	ports := map[paths.Mode]int{paths.Off: e.settings.TorrentPort, paths.VPNOnly: e.settings.TorrentPort}
	for _, m := range []paths.Mode{paths.Off, paths.Alongside, paths.VPNOnly} {
		s, err := torrent.NewSession(torrent.Config{
			Changed: func(t *torrent.Torrent) { e.queue.MarkDirty(t.ID()) },
			Finished: func(t *torrent.Torrent) {
				markTorrent(t.ID(), t.Path())
				e.notifyFinished(t.Summary(), t.Path())
			},
			Ratio: func() float64 {
				e.mu.Lock()
				defer e.mu.Unlock()
				return e.settings.SeedRatio
			},
			PeersPerLine: func() int {
				e.mu.Lock()
				defer e.mu.Unlock()
				return e.settings.PeersPerLine
			},
			OnExists: func() string { // the engine's values are the torrent's
				e.mu.Lock()
				defer e.mu.Unlock()
				return e.settings.OnExists
			},
			Ask:        e.askTorrent,
			ETAWindow:  e.ETAWindow,
			Port:       ports[m],
			Version:    Version,
			Completion: e.pieces,
			Unclean:    e.unclean,
		})
		if err != nil {
			for _, s := range e.sessions {
				s.Close()
			}
			if e.pieces != nil {
				e.pieces.Close()
			}
			return nil, err
		}
		e.sessions[m] = s
	}
	e.loadDownloads()
	e.loadVPN()
	return e, nil
}

func (e *Engine) Dir() string { return e.dir }

// session runs the torrents of VPN mode m.
func (e *Engine) session(m paths.Mode) *torrent.Session {
	if s := e.sessions[m]; s != nil {
		return s
	}
	return e.sessions[paths.Off]
}

// Run serves the API and drives the queue until Shutdown.
func (e *Engine) Run() {
	e.running.Store(true)
	defer close(e.ran)
	if e.ln != nil {
		go ipc.Serve(e.ln, e)
	}
	e.maps.Add(1)
	go func() {
		defer e.maps.Done()
		e.mapPorts()
	}()
	t := time.NewTicker(time.Second)
	defer t.Stop()
	last := time.Now()
	var sent lastSent
	var tm tickTimer
	// Listing the adapters can take a while (many virtual NICs): not in the tick.
	var listing, flushing sync.WaitGroup
	defer listing.Wait()
	defer flushing.Wait()
	listing.Add(1)
	go func() {
		defer listing.Done()
		lt := time.NewTicker(10 * time.Second)
		defer lt.Stop()
		for {
			select {
			case <-e.quit:
				return
			case <-lt.C:
				e.listInterfaces()
			}
		}
	}()
	for {
		select {
		case <-e.quit:
			return
		case <-e.schedReq:
			e.schedule()
			now := time.Now()
			e.updateSnapshot(now.Sub(last))
			last = now
			e.push(&sent)
		case <-e.pushReq:
			now := time.Now()
			e.updateSnapshot(now.Sub(last))
			last = now
			e.push(&sent)
		case now := <-t.C:
			tm.begin()
			if e.settingsDirty.Load() { // not in the tick: the write may be slow
				flushing.Add(1)
				go func() {
					defer flushing.Done()
					e.flushSettings()
				}()
			}
			e.tickVPN(now)
			e.syncTorrentIfaces()
			e.updates.checkUpdate(now)
			e.syncSets()
			e.schedule()
			tm.phase(0)
			e.updateSnapshot(now.Sub(last))
			last = now
			tm.phase(1)
			e.push(&sent)
			tm.phase(2)
			e.queue.SaveSoon() // after the push, and off the tick: the disk never delays an update
			tm.phase(3)
			tm.log(e)
		}
	}
}

// pushDelay gathers the calls of a click or two into one push.
const pushDelay = 75 * time.Millisecond

// requestSchedule has Run give a slot to what was just added now: a link
// otherwise waits for the next one-second tick before its probe starts.
func (e *Engine) requestSchedule() {
	select {
	case e.schedReq <- struct{}{}:
	default:
	}
}

// requestPush has Run push the state in a moment instead of at the next tick.
func (e *Engine) requestPush() {
	if e.pushPending.CompareAndSwap(false, true) {
		time.AfterFunc(pushDelay, func() {
			e.pushPending.Store(false)
			select {
			case e.pushReq <- struct{}{}:
			default:
			}
		})
	}
}

// lastSent is the state and badge events last sent.
type lastSent struct{ state, badge []byte }

// push sends the clients what changed since sent. Only a state that changed:
// idle, the clients redraw nothing. A new client asks for the state itself
// (hello, getState, watch). Only clients that watch get the state; the others
// get the small badge event. With no client of a kind there is nothing to
// encode (the tray reads Snapshot).
func (e *Engine) push(sent *lastSent) {
	watchers, others := e.audience()
	snap := e.Snapshot()
	if watchers == 0 {
		sent.state = nil // a client that watches from now on gets today's state itself
	} else if b, err := ipc.EncodeEvent("state", snap); err == nil && !bytes.Equal(b, sent.state) {
		sent.state = b
		e.sendWhere(b, true, func(c *client) bool { return !c.unwatch })
	}
	stale := e.badgeStale.Swap(false)
	if others == 0 {
		sent.badge = nil
	} else if b, err := ipc.EncodeEvent("badge", badgeOf(snap.Downloads)); err == nil && (stale || !bytes.Equal(b, sent.badge)) {
		sent.badge = b
		e.sendWhere(b, true, func(c *client) bool { return c.unwatch })
	}
}

// QuitRequested is closed when a client (an upgrade or the uninstaller) asks
// the engine to quit; the tray then quits as if from its menu.
func (e *Engine) QuitRequested() <-chan struct{} { return e.quitReq }

// QuitByUser tells the browsers the user quit the engine, so they don't start
// it again by reconnecting. An upgrade's quit doesn't: its new engine is wanted.
func (e *Engine) QuitByUser() {
	e.broadcast("quit", nil)
	e.mu.Lock()
	cs := make([]*ipc.Conn, 0, len(e.clients))
	for c := range e.clients {
		cs = append(cs, c)
	}
	e.mu.Unlock()
	var wg sync.WaitGroup
	for _, c := range cs { // the engine exits next: let the event out first
		wg.Add(1)
		go func() { defer wg.Done(); c.Sync(time.Second) }()
	}
	wg.Wait()
}

// Shutdown saves everything, then lets go of the pipe: whoever waits for the
// pipe to be free finds the state on disk.
func (e *Engine) Shutdown() {
	e.quitOnce.Do(func() {
		defer removeOwnDir(e.dir)
		close(e.quit)
		e.stop()
		if e.running.Load() {
			// A tick under way would start downloads again after they are
			// stopped, and use the sessions after they are closed.
			<-e.ran
		}
		// Colours assigned since the last tick's flush: no tick comes now. Saved
		// before the pipe closes, so a new engine can't read the older file.
		e.settingsMu.Lock()
		if e.settingsDirty.Load() {
			e.saveCommit(nil)
		}
		e.settingsShut = true // a client's commit queued behind this one would write after the pipe closes
		e.settingsMu.Unlock()
		e.maps.Wait()
		e.unmapPorts()
		e.setsMu.Lock()
		for _, s := range e.sets {
			s.Stop() // first: what they freed is saved with the parts
		}
		e.setsMu.Unlock()
		e.queue.Close()
		if e.ln != nil {
			e.ln.Close()
		}
		for _, s := range e.sessions {
			s.Close()
		}
		if e.pieces != nil {
			e.pieces.Close()
		}
		e.vpn.Close()
		e.mu.Lock()
		own := e.own
		e.mu.Unlock()
		if own != nil {
			own.Close()
		}
		e.mu.Lock()
		for _, ent := range e.ifaces {
			ent.socks.Close()
			if ent.binding != nil {
				ent.binding.Close()
			}
		}
		e.mu.Unlock()
		markStopped(e.dir) // last: everything is saved
	})
}

// runningMarker is a file in the data folder that is there while an engine
// runs: found at the start, the last engine didn't stop cleanly.
const runningMarker = "running"

// markRunning marks the engine in dir as running, and says whether the last
// one stopped without Shutdown.
func markRunning(dir string) (unclean bool) {
	p := filepath.Join(dir, runningMarker)
	_, err := os.Stat(p)
	if err := atomicfile.Write(p, nil, 0o644); err != nil {
		log.Printf("marking the engine as running: %v", err)
	}
	return err == nil
}

// markStopped says the engine in dir stopped cleanly.
func markStopped(dir string) {
	if err := os.Remove(filepath.Join(dir, runningMarker)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		log.Printf("marking the engine as stopped: %v", err)
	}
}

// get is for what only HTTP downloads have: links, hashes, landing pages.
func (e *Engine) get(id string) (*download.Download, error) {
	j, err := e.queue.Get(id)
	if err != nil {
		return nil, err
	}
	d, ok := j.(*download.Download)
	if !ok {
		return nil, fmt.Errorf("%q is not an HTTP download", id)
	}
	return d, nil
}

// schedule lets the queue start what it can, under the current limit and paths.
func (e *Engine) schedule() {
	e.mu.Lock()
	limit, snap, week := e.settings.MaxParallel, e.pathSnapshotLocked(), e.settings.QueueWindow
	capSlotless := e.settings.SlotlessTorrents
	e.mu.Unlock()
	e.queue.SetSlotlessCap(capSlotless)
	e.queue.SetWindow(week.Open(time.Now()))
	e.queue.Schedule(limit, snap)
	e.noteResuming()
	e.noticeVPN(!paths.For(paths.VPNOnly, snap.FirstTunnelsOnly()).Wait, !paths.For(paths.VPNOnly, snap).Wait)
}

// noticeVPN tells the user once when downloads stop because the VPN dropped,
// and once when they go on: a balloon each time, and VPNDown in the state for
// the pages' banner. Startup waits are shown on the cards.
func (e *Engine) noticeVPN(firstUp, anyUp bool) {
	var torrents, http bool
	for _, j := range e.queue.List() {
		if j.WaitingForVPN() {
			if j.Yields() {
				torrents = true
			} else {
				http = true
			}
		}
	}
	e.mu.Lock()
	was := e.vpnDown
	e.vpnDown = (torrents && e.torrentTunnelSeenUp) || (http && e.httpTunnelSeenUp)
	e.torrentTunnelSeenUp = e.torrentTunnelSeenUp || firstUp
	e.httpTunnelSeenUp = e.httpTunnelSeenUp || anyUp
	down := e.vpnDown
	e.mu.Unlock()
	switch {
	case down && !was:
		log.Printf("VPN disconnected: downloads under VPN only stopped")
		notify("VPN disconnected", "Downloads that use only the VPN stopped.", nil)
	case was && !down:
		log.Printf("VPN connected again: downloads continue")
		notify("VPN connected again", "Downloads continue.", nil)
	}
}

// settingsTouchedLocked marks a change made to e.settings in place, under
// e.mu: settingsMu comes before e.mu, so the save is left to the tick.
func (e *Engine) settingsTouchedLocked() {
	e.settingsGen++
	e.settingsDirty.Store(true)
}

// flushSettings saves what settingsTouchedLocked left, or a save that failed.
// A commit in progress saves it anyway, so a held settingsMu is skipped.
func (e *Engine) flushSettings() {
	if !e.settingsMu.TryLock() {
		return
	}
	defer e.settingsMu.Unlock()
	if !e.settingsDirty.Load() {
		return
	}
	if _, err := e.saveCommit(nil); err != nil {
		if e.settingsFails++; e.settingsFails == 3 {
			notify("Settings not saved", "DMS² couldn't save its settings ("+err.Error()+"). It keeps trying.", nil)
		}
	}
}

func (e *Engine) saveSettings(s Settings) error {
	err := error(nil)
	if e.beforeSave != nil {
		err = e.beforeSave()
	}
	if err == nil {
		err = atomicfile.WriteJSON(filepath.Join(e.dir, "settings.json"), s)
	}
	if err != nil {
		err = fmt.Errorf("saving settings: %w", err)
		log.Print(err)
		return err
	}
	return nil
}

func (e *Engine) ETAWindow() time.Duration {
	e.mu.Lock()
	defer e.mu.Unlock()
	return time.Duration(e.settings.ETAWindowSec) * time.Second
}

// ArchiveKeeping is download.Env's. Downloads ask for it under their own
// lock, so it reads a copy of the setting rather than take e.mu.
func (e *Engine) ArchiveKeeping() string {
	if k, ok := e.keeping.Load().(string); ok {
		return k
	}
	return download.KeepAuto
}

// keepingNow copies the archiveKeeping setting for ArchiveKeeping; with e.mu held.
func (e *Engine) keepingNow() { e.keeping.Store(e.settings.ArchiveKeeping) }

func (e *Engine) Changed(d *download.Download) { e.queue.MarkDirty(d.ID()) }

func (e *Engine) Save(d *download.Download) error { return e.queue.SaveNow(d.ID()) }

func (e *Engine) SFTPStore() *download.SFTPStore { return e.sftp }

// Finished says a download ended. The files of one group (a Metalink's, a
// split archive's parts) say so once, when the last of them has ended: a
// balloon per part would queue up for minutes.
func (e *Engine) Finished(d *download.Download) {
	e.requestSchedule() // its slot goes to the next one now
	s := d.Summary()
	if s.Group == "" {
		e.notifyFinished(s, d.Path())
		return
	}
	var group []download.Summary
	for _, j := range e.queue.List() {
		if j.Group() == s.Group {
			group = append(group, j.Summary())
		}
	}
	title, msg, ok := groupNotice(group)
	e.mu.Lock()
	if e.groupSaid == nil {
		e.groupSaid = map[string]bool{}
	}
	said := e.groupSaid[s.Group]
	if ok {
		e.groupSaid[s.Group] = true // two parts ending together: the second finds it said
	} else {
		delete(e.groupSaid, s.Group) // a part is going again: the next end says so too
	}
	on := e.settings.NotifyDone
	e.mu.Unlock()
	switch {
	case !ok || said:
	case len(group) < 2:
		e.notifyFinished(s, d.Path())
	case on:
		notify(title, msg, func() { winutil.ShowInFolder(d.Path()) })
	}
}

// groupNotice is the balloon for a group's files once all of them have ended:
// "" and false if the group is empty or one still goes, waits or is paused.
func groupNotice(group []download.Summary) (title, msg string, ok bool) {
	if len(group) == 0 {
		return "", "", false
	}
	failed := 0
	for _, s := range group {
		switch s.Status {
		case download.StatusCompleted:
		case download.StatusFailed:
			failed++
		default:
			return "", "", false
		}
	}
	name := group[0].GroupName
	if name == "" {
		name = group[0].Filename
	}
	if failed == 0 {
		return "Downloads complete", fmt.Sprintf("%s: %d files complete", name, len(group)), true
	}
	return "Downloads finished with errors", fmt.Sprintf("%s: %d of %d files complete, %d failed", name, len(group)-failed, len(group), failed), true
}

// notify shows a tray balloon, running click when it is clicked; tests switch it off.
var notify = winutil.NotifyClick

// isForeground says whether a window is the one in front (winutil.IsForeground); tests set it.
var isForeground = winutil.IsForeground

// openFile and recycleFile act on a finished download's file; tests switch them off.
var (
	openFile    = winutil.OpenFile
	recycleFile = winutil.Recycle
)

// programExts are the types Windows runs (or installs, or runs code from) when
// they are opened: mostly those its attachment manager calls high risk.
var programExts = func() map[string]bool {
	m := map[string]bool{}
	for _, x := range strings.Fields(`.exe .msi .msp .mst .bat .cmd .com .pif .scr .cpl .lnk .url .scf .ps1 .psc1 .vb .vbs .vbe .js .jse
		.ws .wsf .wsh .wsc .sct .hta .jar .reg .msc .inf .ins .shb .shs .chm .hlp .gadget .xll .ade .adp .mde
		.application .appref-ms .settingcontent-ms .appx .appxbundle .msix .msixbundle .appinstaller`) {
		m[x] = true
	}
	return m
}()

// runsAsProgram says whether opening path would run it.
func runsAsProgram(path string) bool { return programExts[strings.ToLower(filepath.Ext(path))] }

// confirmRun asks before a program is opened; tests set it. OK is "Run" (a message box cannot rename it).
var confirmRun = func(name string) bool {
	return winutil.Dialog(winutil.AppName, name+" is a program. Run it?\n\nOK runs it, Cancel does not.",
		windows.MB_OKCANCEL|windows.MB_ICONWARNING|windows.MB_DEFBUTTON2) == winutil.IDOK
}

// markTorrent writes the Mark of the Web on every file under path, the
// torrent's file or folder. No URL: a torrent's files come from peers.
func markTorrent(id, path string) {
	if path == "" {
		return
	}
	filepath.WalkDir(path, func(p string, de fs.DirEntry, err error) error {
		if err == nil && de.Type().IsRegular() {
			if err := winutil.MarkFromInternet(p, "", ""); err != nil {
				log.Printf("torrent %s: marking a %s as from the internet: %v", id, filepath.Ext(p), err)
				return filepath.SkipAll // the volume takes no streams: the rest won't either
			}
		}
		return nil
	})
}

// finishNotice is the balloon for a download that ended: its title and text,
// and whether the notifyDone setting allows one.
func finishNotice(s download.Summary, on bool) (title, msg string, ok bool) {
	if !on {
		return "", "", false
	}
	if s.Status == download.StatusCompleted || s.Status == torrent.StatusSeeding {
		msg = s.Filename
		if f := s.Folder; f != nil && f.On && f.Out != "" {
			msg = "Extracted to " + filepath.Base(f.Out)
		}
		return "Download complete", msg, true
	}
	return "Download failed", s.Filename + ": " + s.Error, true
}

// notifyFinished says a download ended; a click on a finished one shows it in its folder.
func (e *Engine) notifyFinished(s download.Summary, path string) {
	e.mu.Lock()
	on := e.settings.NotifyDone
	e.mu.Unlock()
	title, msg, ok := finishNotice(s, on)
	if !ok {
		return
	}
	var click func()
	if title == "Download complete" {
		click = func() { winutil.ShowInFolder(path) }
	}
	notify(title, msg, click)
}

func (e *Engine) PauseAll()  { e.queue.PauseAll() }
func (e *Engine) ResumeAll() { e.queue.ResumeAll() }

// setVPNAll gives every unfinished download (or, with torrents, every
// torrent) VPN mode m. An HTTP download switches paths within a tick. A
// torrent leaves the swarm and joins again through m's session; one still
// asked about the VPN, or whose files are being chosen, keeps waiting for the user.
func (e *Engine) setVPNAll(torrents bool, m paths.Mode) {
	for _, j := range e.queue.List() {
		var err error
		switch j := j.(type) {
		case *download.Download:
			if !torrents && j.Status() != download.StatusCompleted {
				err = j.SetVPN(m)
			}
		case *torrent.Torrent:
			st := j.State()
			if torrents && !st.AskVPN && st.Status != torrent.StatusChoosing && st.Status != download.StatusCompleted {
				err = e.moveTorrent(j, m)
			}
		}
		if err != nil {
			log.Printf("VPN mode for %s: %v", j.ID(), err)
		}
	}
	e.schedule() // pause them for a tunnel, or start them again, now
}

// moveTorrent puts a torrent in the session of VPN mode m, keeping its state
// and its place in the queue.
func (e *Engine) moveTorrent(t *torrent.Torrent, m paths.Mode) error {
	st := t.State()
	if st.VPN == m {
		return nil
	}
	active := t.Active()
	if active || st.WaitVPN {
		as := download.StatusQueued // back in line, keeping its place
		if !st.Finished.IsZero() {
			as = torrent.StatusSeeding
		}
		if active {
			t.Stop(as)
			st = t.State()
		} else {
			st.Status, st.Error = as, ""
		}
	}
	st.VPN, st.WaitVPN = m, false
	nt, err := e.session(m).Add(st)
	if err != nil {
		return err
	}
	return e.queue.Replace(t, nt)
}

// chooseTorrentVPN answers a new torrent's VPN question, moving it to the
// session of that mode before it joins the swarm.
func (e *Engine) chooseTorrentVPN(id, vpn string) (*torrent.Torrent, error) {
	t, err := e.getTorrent(id)
	if err != nil {
		if errors.Is(err, errNotTorrent) {
			return nil, fmt.Errorf("%q isn't waiting for a VPN choice", id)
		}
		return nil, err
	}
	if !t.State().AskVPN || t.Active() {
		return nil, fmt.Errorf("%q isn't waiting for a VPN choice", id)
	}
	st := t.State()
	st.VPN, st.AskVPN, st.Status = paths.ParseMode(vpn, paths.Off), false, download.StatusQueued
	nt, err := e.session(st.VPN).Add(st)
	if err != nil {
		return nil, err
	}
	// Started with the replacement, under the queue's gate: learns the files through the chosen paths, or goes back to choosing them.
	if err := e.queue.ReplaceStart(t, nt); err != nil {
		return nil, err
	}
	return nt, nil
}

// pickerOwnerLocked is the Downloads window a picker opens over, 0 when it
// has none. Only while it is in front, so the click came from it: open behind
// the browser, it would come up with the picker asked for from the toolbar
// popup, and that picker didn't take clicks.
func (e *Engine) pickerOwnerLocked() uintptr {
	if h, ok := e.window.(windowHandle); ok {
		if w := h.Handle(); w != 0 && isForeground(w) {
			return w
		}
	}
	return 0
}

// PickFolder shows the folder picker for a download's folder to extract into,
// over the Downloads window when it is open, and sets the folder chosen; once
// one is set, choosing another moves what is extracted there. It
// returns at once: the picker can stay open longer than a request may take,
// and the extension's popup closes as soon as it opens. The choice shows up
// in the download's state.
func (e *Engine) PickFolder(id string) error {
	d, err := e.get(id)
	if err != nil {
		return err
	}
	st := d.State()
	f := st.Folder
	if f == nil || !f.On || st.Status == download.StatusCompleted {
		return errors.New("this download isn't being extracted as a folder")
	}
	e.mu.Lock()
	start := e.settings.SaveDir
	if f.Into != "" {
		start = f.Into // a move: from where it is
	}
	e.mu.Unlock()
	name := st.Filename
	if name == "" {
		name = "the archive"
	}
	go func() {
		title := "Choose where to extract " + name
		if f.Into != "" {
			title = "Choose where to move the files extracted from " + name
		}
		dir, err := e.pickFrom(start, title)
		if err != nil {
			log.Printf("download %s: the folder picker: %v", id, err)
			return
		}
		if dir == "" {
			return
		}
		if err := e.SetFolder(id, nil, &dir, nil); err != nil {
			log.Printf("download %s: the folder chosen: %v", id, err)
		}
	}()
	return nil
}

// SetDir moves an unfinished HTTP download's partial file into dir and saves
// the download there from now on (see download.SetDir).
func (e *Engine) SetDir(id, dir string) error {
	d, err := e.get(id)
	if err != nil {
		return err
	}
	if dir, err = e.cleanDestination(dir); err != nil {
		return err
	}
	if dir == "" {
		return errors.New("not a folder")
	}
	return d.SetDir(dir)
}

// RenameFile changes the file name of an unfinished HTTP download (see
// download.Rename). A running download is paused for it and resumed after, so
// the partial file isn't open.
func (e *Engine) RenameFile(id, name string) error {
	d, err := e.get(id)
	if err != nil {
		return err
	}
	if d.Running() {
		if err := e.queue.Pause(id); err != nil {
			return err
		}
		defer e.queue.Resume(id)
	}
	return d.Rename(name)
}

// pickFrom shows the folder picker over the Downloads window, starting at
// start. An empty answer means it was cancelled.
func (e *Engine) pickFrom(start, title string) (string, error) {
	start, err := e.cleanDestination(start)
	if err != nil {
		start = "" // Let Windows choose the starting folder.
	}
	return e.showFolderPicker(start, title)
}

func (e *Engine) showFolderPicker(start, title string) (string, error) {
	e.mu.Lock()
	owner, pick := e.pickerOwnerLocked(), e.pickFolder
	e.mu.Unlock()
	dir, ok := pick(owner, start, title)
	if !ok {
		return "", nil
	}
	return e.approvePickedDestination(dir)
}

// BrowseFolder is Other folder… for a folder the page itself uses (the Add
// box, a torrent's Save to): the picker's answer, "" if cancelled. It waits
// for the picker, so it serves the Downloads window; the toolbar popup closes
// as soon as the picker opens.
func (e *Engine) BrowseFolder(start string) (string, error) {
	if start != "" {
		dir, err := e.cleanDestination(start)
		if err != nil {
			return "", err
		}
		return e.showFolderPicker(dir, "Choose the save folder")
	}
	e.mu.Lock()
	start = e.settings.SaveDir
	e.mu.Unlock()
	return e.pickFrom(start, "Choose the save folder")
}

// AddFromFiles is the Add box's File…: Windows' file picker for .torrent and
// Metalink files, over the Downloads window when it is open, and each file
// chosen added with vpn and dir as the box has them. It returns at once (the
// toolbar popup closes as soon as the picker opens): what is added shows in
// the list, and a file that can't be, in a notification.
func (e *Engine) AddFromFiles(vpn, dir string) {
	e.mu.Lock()
	owner := e.pickerOwnerLocked()
	e.mu.Unlock()
	go func() {
		for _, f := range winutil.PickFiles(windows.Handle(owner), "Add .torrent or Metalink files", "Torrent and Metalink files", "*.torrent;*.meta4;*.metalink") {
			if _, err := e.Add(AddRequest{FilePath: f, VPN: vpn, Dir: dir}); err != nil {
				notify("Not added", filepath.Base(f)+": "+err.Error(), nil)
			}
		}
	}()
}

// PickDir shows the picker for an unfinished download's save folder and moves
// it there. Like PickFolder it returns at once and the result shows in the
// download's state.
func (e *Engine) PickDir(id string) error {
	d, err := e.get(id)
	if err != nil {
		return err
	}
	start := d.State().Dir
	go func() {
		dir, err := e.pickFrom(start, "Choose the save folder")
		if err != nil {
			log.Printf("download %s: the folder picker: %v", id, err)
		}
		if dir != "" {
			if err := e.SetDir(id, dir); err != nil {
				log.Printf("download %s: the save folder chosen: %v", id, err)
			}
		}
	}()
	return nil
}

// PickSaveFolder shows the folder picker for the Download folder setting and
// saves the folder chosen. Like PickFolder it returns at once; the new
// setting arrives in the settings the page is sent.
func (e *Engine) PickSaveFolder() {
	e.mu.Lock()
	start := e.settings.SaveDir
	e.mu.Unlock()
	go func() {
		dir, err := e.pickFrom(start, "Choose the download folder")
		if err != nil {
			log.Printf("download folder picker: %v", err)
		}
		if dir != "" {
			e.applySettings(func(s *Settings) { s.SaveDir = dir })
		}
	}()
}

// SetFolder sets a download's folder to extract into, which becomes the last
// one used, and switches Download as folder on or off; either may be nil.
// A part of a split archive sets them for its whole Set.
func (e *Engine) SetFolder(id string, on *bool, into, keep *string) error {
	d, err := e.get(id)
	if err != nil {
		return err
	}
	dir := ""
	if into != nil { // the same check as any other folder a client names: no device path, no Startup or program folder
		if dir, err = e.cleanDestination(*into); err != nil {
			return err
		}
		if dir == "" {
			return errors.New("not a folder")
		}
	}
	// The switch first: refused, it leaves the folder and the setting as they were.
	if on != nil {
		if err := d.SetFolder(*on); err != nil {
			return err
		}
	}
	if keep != nil {
		if err := d.SetArchiveKeeping(*keep); err != nil {
			return err
		}
	}
	if into != nil {
		if err := d.SetFolderInto(dir); err != nil {
			return err
		}
		e.applySettings(func(s *Settings) { s.useFolder(dir) })
	}
	// The other parts of a split archive take the same: with another folder
	// they would no longer be one Set. One that can't (it is complete) stays.
	if err := d.ApplyToMates(on, into, keep); err != nil {
		log.Printf("folder of %s: a part of its Set kept its own: %v", id, err)
	}
	return nil
}

func (e *Engine) Remove(id string, deleteFile bool) error {
	if err := e.queue.Remove(id, deleteFile); err != nil {
		return err
	}
	e.forgetResolves([]string{id})
	return nil
}

// RemoveMany removes these downloads in one pass; an id that is gone is
// skipped. The error names each one that stayed because its state couldn't be deleted.
func (e *Engine) RemoveMany(ids []string, deleteFile bool) error {
	gone, failed := e.queue.RemoveMany(ids, deleteFile)
	e.forgetResolves(gone)
	var errs []error
	for _, id := range ids { // in the order asked
		if err := failed[id]; err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", id, err))
		}
	}
	return errors.Join(errs...)
}

func (e *Engine) forgetResolves(ids []string) {
	e.mu.Lock()
	own := e.own
	for _, id := range ids {
		delete(e.learning, id)
		delete(e.ownLearning, id)
	}
	defer func() {
		e.mu.Unlock()
		// After the lock: the resolver's hooks take it.
		if own != nil {
			for _, id := range ids {
				own.Cancel(id)
			}
		}
	}()
	for k := range e.resolves {
		for _, id := range ids {
			if strings.HasPrefix(k, id+"|") {
				delete(e.resolves, k)
				break
			}
		}
	}
}
