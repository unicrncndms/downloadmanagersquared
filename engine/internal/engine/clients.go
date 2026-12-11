package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"strings"
	"time"

	"downloadmanagersquared/engine/internal/download"
	"downloadmanagersquared/engine/internal/install"
	"downloadmanagersquared/engine/internal/ipc"
	"downloadmanagersquared/engine/internal/paths"
	"downloadmanagersquared/engine/internal/resolver"
	"downloadmanagersquared/engine/internal/winutil"
)

type client struct {
	extension        bool
	noResolve        bool   // said resolves: false (no proxy.onRequest or containers): never sent a resolve
	unwatch          bool   // said unwatch: gets a badge event, not the whole state
	seq              int64  // higher = connected later
	browser          string // the exe of the browser the extension runs in, from its hello
	browserPID       uint32 // checked against the pipe peer's parent before raising a window
	lastBrowserFront time.Time
	inProcess        bool   // the Downloads window's Dial connection: its hello never names a browser exe
	userAgent        string // that browser's, from its hello
}

var errBrowserIdentity = errors.New("browser process is not verified")

func (e *Engine) frontBrowserWindow(c *ipc.Conn, raw []byte, front func(*ipc.Conn, string, uint32) error) error {
	if p, err := decode[map[string]json.RawMessage](raw); err != nil || len(p) != 0 {
		return errors.New("frontBrowserWindow takes no params")
	}
	e.mu.Lock()
	cl := e.clients[c]
	if cl == nil || cl.inProcess || !cl.extension || cl.browserPID == 0 || cl.browser == "" {
		e.mu.Unlock()
		return errBrowserIdentity
	}
	if time.Since(cl.lastBrowserFront) < time.Second {
		e.mu.Unlock()
		return nil
	}
	cl.lastBrowserFront = time.Now()
	exe, pid := cl.browser, cl.browserPID
	e.mu.Unlock()
	return front(c, exe, pid)
}

func frontConnectedBrowser(c *ipc.Conn, exe string, pid uint32) error {
	browser, err := c.NativeHostBrowser()
	if err != nil {
		return errBrowserIdentity
	}
	defer browser.Close()
	if browser.PID != pid || !strings.EqualFold(browser.Exe, exe) {
		return errBrowserIdentity
	}
	return winutil.FrontBrowserWindow(browser.PID)
}

type resolveReq struct {
	ID        string `json:"id"`
	Iface     string `json:"iface"`
	IfaceName string `json:"ifaceName"`
	PageURL   string `json:"pageUrl"`
	SocksPort int    `json:"socksPort"`
	Attempt   string `json:"attempt,omitempty"`
	Learn     bool   `json:"learn,omitempty"` // only to record the recipe: no link is reported
	// CookieStore is the browser's cookie store the download came from: its
	// cookies for the landing page are copied into the resolve's container.
	CookieStore string `json:"cookieStore,omitempty"`
	Browser     string `json:"-"` // only the extension in this browser gets it ("" = any)
	Own         bool   `json:"-"` // the engine's resolver runs it: no extension gets it
	tunnelGen   int
	run         <-chan struct{}
}

// RequestResolve has the extension in the browser the download came from open
// its page through ifaceID: the page's clicks are learned in that browser, and
// its cookies are there. If that browser isn't running, it is started and
// gets the request once its extension connects. A Chromium download, or any
// while no extension can resolve, goes to the engine's resolver (ownsLocked).
func (e *Engine) RequestResolve(id, ifaceID, pageURL, browser string) {
	if browser != "" {
		if fi, err := os.Stat(browser); err != nil || fi.IsDir() {
			browser = "" // uninstalled since: any browser will do
		}
	}
	store := ""
	var run <-chan struct{}
	if d, err := e.get(id); err == nil {
		store = d.CookieStore()
		if paths.TunnelSlotOf(ifaceID) > 1 {
			run = d.ResolveRun()
		}
	}
	e.mu.Lock()
	key := id + "|" + ifaceID
	req := e.resolveReqLocked(id, ifaceID, pageURL, browser)
	if paths.TunnelSlotOf(ifaceID) > 1 {
		if _, pending := e.resolves[key]; pending {
			e.mu.Unlock()
			return // the browser already has (or is waiting to get) this resolve
		}
		req.Attempt, req.run = newID(), run
	}
	req.CookieStore = store
	c := e.extensionForLocked(browser)
	req.Own = e.ownsLocked(browser)
	own := e.own
	e.resolves[key] = req
	start := c == nil && !req.Own && browser != "" && time.Since(e.started[strings.ToLower(browser)]) > time.Minute
	if start {
		e.started[strings.ToLower(browser)] = time.Now()
	}
	if !req.Own && c != nil {
		c.Emit("resolve", req)
	}
	explained := e.settings.ResolverExplained
	e.mu.Unlock()
	log.Printf("resolve %s via %s", id, req.IfaceName)
	switch {
	case req.Own:
		go e.startOwn(own, req)
	case start:
		if err := startBrowser(browser, ""); err != nil {
			log.Printf("starting the browser for a resolve: %v", err)
		}
	}
	if !explained {
		e.explainResolver(pageURL) // after the dispatch, which must not wait for its save; downloads call RequestResolve on a goroutine of its own, holding no lock
	}
}

// explainResolver says once, at the first resolve, why browser windows open:
// unexplained, it looks like a hijack, and closing them fails the resolve.
func (e *Engine) explainResolver(pageURL string) {
	first := false
	if _, err := e.applySettings(func(s *Settings) { first, s.ResolverExplained = !s.ResolverExplained, true }); err != nil || !first {
		return
	}
	site := "the download's page"
	if u, err := url.Parse(pageURL); err == nil && u.Hostname() != "" {
		site = u.Hostname()
	}
	notify("Why browser windows open", "DMS² opens "+site+" once per connection, to get each one its own link. Leave the windows open: they close themselves. Click for more.",
		func() { startBrowser("", resolverGuide) })
}

// resolverGuide is the guide's section on sites with a link per IP.
var resolverGuide = "https://github.com/" + install.Repo + "/blob/main/docs/guide.md#sites-with-a-link-per-ip"

func (e *Engine) resolveReqLocked(id, ifaceID, pageURL, browser string) resolveReq {
	req := resolveReq{ID: id, Iface: ifaceID, PageURL: pageURL, Browser: browser}
	if base, tun := paths.IfaceOf(ifaceID); tun {
		if st, ok := e.vpn.StatusFor(ifaceID, time.Now()); ok && e.ifaces[base] != nil {
			req.IfaceName, req.SocksPort = e.tunnelNameLocked(base, st.Slot), st.SocksPort
			req.tunnelGen = st.Gen
		}
	} else if ent := e.ifaces[ifaceID]; ent != nil {
		req.IfaceName, req.SocksPort = e.nameLocked(ifaceID, ent.info.Name), ent.socks.Port()
	}
	return req
}

// RecordRecipe has the browser a download came from record its landing
// page's recipe now, through the main interface, while the download keeps its
// link: a resolve marked learn, outside needResolve, so no link changes.
func (e *Engine) RecordRecipe(id string) error {
	d, err := e.get(id)
	if err != nil {
		return err
	}
	st := d.State()
	if st.PageURL == "" {
		return fmt.Errorf("%s has no landing page", st.Filename)
	}
	e.mu.Lock()
	if e.ownsLocked(st.Browser) {
		req := e.resolveReqLocked(id, paths.MainInterface(e.pathSnapshotLocked()), st.PageURL, st.Browser)
		req.Learn = true
		e.ownLearning[id] = true
		own := e.own
		e.mu.Unlock()
		if err := e.checkRecordingDownload(id); err != nil {
			return err
		}
		log.Printf("recording a recipe for %s via %s in the engine's browser", id, req.IfaceName)
		go e.startOwn(own, req)
		return nil
	}
	c := e.extensionForLocked(st.Browser)
	if c == nil {
		e.mu.Unlock()
		return errors.New("the browser this download came from isn't running")
	}
	req := e.resolveReqLocked(id, paths.MainInterface(e.pathSnapshotLocked()), st.PageURL, st.Browser)
	req.CookieStore = st.CookieStore
	req.Learn = true
	e.learning[id] = c
	e.mu.Unlock()
	if err := e.checkRecordingDownload(id); err != nil {
		return err
	}
	log.Printf("recording a recipe for %s via %s", id, req.IfaceName)
	c.Emit("resolve", req)
	return nil
}

// checkRecordingDownload runs without e.mu: queue operations take their own
// lock, and queue callbacks may need e.mu. Removal clears recordings after
// removing the row, so either it or this check cleans up a racing recording.
func (e *Engine) checkRecordingDownload(id string) error {
	if _, err := e.queue.Get(id); err != nil {
		e.mu.Lock()
		delete(e.learning, id)
		delete(e.ownLearning, id)
		e.mu.Unlock()
		return err
	}
	return nil
}

// canRecordLocked: the Record recipe button. An unfinished HTTP download with a
// landing page, a browser to record in (its extension, or the engine's
// browser) and no recipe for that host in the resolver's family; with no resolve or
// recording running for it. resolving is resolvingIDsLocked, built once per tick.
func (e *Engine) canRecordLocked(s download.Summary, browser string, resolving map[string]bool) bool {
	if s.Kind != "" || s.Status == download.StatusCompleted || s.PageURL == "" {
		return false
	}
	if c := e.learning[s.ID]; (c != nil && e.clients[c] != nil) || e.ownLearning[s.ID] {
		return false
	}
	if resolving[s.ID] {
		return false
	}
	for _, l := range s.Links {
		if l.Status == download.LinkResolving {
			return false
		}
	}
	own := e.ownsLocked(browser)
	if !own && e.extensionForLocked(browser) == nil {
		return false // no browser to record in
	}
	u, err := url.Parse(s.PageURL)
	if err != nil {
		return false
	}
	key := resolver.RecipeKey(u.Hostname(), own)
	return key != "" && e.recipes.Get(key) == nil
}

// resolvingIDsLocked is the ids of the downloads with a resolve pending: the
// part of each e.resolves key before its "|".
func (e *Engine) resolvingIDsLocked() map[string]bool {
	ids := make(map[string]bool, len(e.resolves))
	for k := range e.resolves {
		id, _, _ := strings.Cut(k, "|")
		ids[id] = true
	}
	return ids
}

// extensionConnectedLocked is whether any browser's extension has said hello.
func (e *Engine) extensionConnectedLocked() bool {
	for _, cl := range e.clients {
		if cl.extension && !cl.inProcess { // the window's own connection says hello too
			return true
		}
	}
	return false
}

// startBrowser starts a browser so its extension connects; tests replace it.
var startBrowser = winutil.OpenBrowser

// extensionLocked is the most recently connected browser extension. Only
// OpenWindow's fallback (WebView2 missing) still needs it.
func (e *Engine) extensionLocked() *ipc.Conn { return e.pickLocked("", false) }

// extensionForLocked is the most recently connected extension that can run a
// resolve, in the browser at exe ("" = in any browser). Every caller sends a
// resolve (or needs one to be possible), so extensions that said they can't are skipped.
func (e *Engine) extensionForLocked(exe string) *ipc.Conn { return e.pickLocked(exe, true) }

// onlyNonResolvingLocked: some extension is connected and none can run a resolve.
func (e *Engine) onlyNonResolvingLocked() bool {
	return e.extensionLocked() != nil && e.extensionForLocked("") == nil
}

func (e *Engine) pickLocked(exe string, resolver bool) *ipc.Conn {
	var best *ipc.Conn
	var seq int64 = -1
	for c, cl := range e.clients {
		if cl.extension && cl.seq > seq && !(resolver && cl.noResolve) && (exe == "" || strings.EqualFold(cl.browser, exe)) {
			best, seq = c, cl.seq
		}
	}
	return best
}

func (e *Engine) broadcast(name string, data any) {
	if b, err := ipc.EncodeEvent(name, data); err == nil {
		e.sendAll(b)
	}
}

// audience is how many clients watch the list (every client does, until it
// says unwatch) and how many do not.
func (e *Engine) audience() (watchers, others int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, cl := range e.clients {
		if cl.unwatch {
			others++
		} else {
			watchers++
		}
	}
	return
}

// setWatching is the watch and unwatch methods. A client that starts to watch
// gets the current state at once.
func (e *Engine) setWatching(c *ipc.Conn, on bool) error {
	e.mu.Lock()
	cl := e.clients[c]
	if cl == nil {
		e.mu.Unlock()
		return nil
	}
	was := !cl.unwatch
	cl.unwatch = !on
	if !on {
		e.mu.Unlock()
		e.badgeStale.Store(true) // the client's badge is only as new as its last state
		return nil
	}
	defer e.mu.Unlock()
	if was {
		return nil
	}
	// Queued under the lock and in order: a push cannot slip a newer state in
	// before this older one, and the answer to watch follows it.
	b, err := ipc.EncodeEvent("state", e.snapshot)
	if err != nil {
		return err
	}
	return c.WriteRaw(b)
}

// sendAll queues an encoded event for every client.
func (e *Engine) sendAll(b []byte) { e.sendWhere(b, false, func(*client) bool { return true }) }

// sendWhere queues an encoded event for the clients keep accepts: in order
// with their other events, or, for latest (a picture of the state), replacing
// one they have not yet taken. The tick never waits on a client.
func (e *Engine) sendWhere(b []byte, latest bool, keep func(*client) bool) {
	e.mu.Lock()
	cs := make([]*ipc.Conn, 0, len(e.clients))
	for c, cl := range e.clients {
		if keep(cl) {
			cs = append(cs, c)
		}
	}
	e.mu.Unlock()
	for _, c := range cs {
		if latest {
			c.WriteLatest(b)
		} else {
			c.WriteRaw(b)
		}
	}
}
