package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"

	"downloadmanagersquared/engine/internal/download"
	"downloadmanagersquared/engine/internal/install"
	"downloadmanagersquared/engine/internal/ipc"
	"downloadmanagersquared/engine/internal/netif"
	"downloadmanagersquared/engine/internal/paths"
	"downloadmanagersquared/engine/internal/pia"
	"downloadmanagersquared/engine/internal/queue"
	"downloadmanagersquared/engine/internal/relver"
	"downloadmanagersquared/engine/internal/torrent"
	"downloadmanagersquared/engine/internal/winutil"
)

// ipc.Handler

func (e *Engine) Connected(c *ipc.Conn) {
	e.mu.Lock()
	e.clientSeq++
	e.clients[c] = &client{seq: e.clientSeq}
	e.mu.Unlock()
}

func (e *Engine) Disconnected(c *ipc.Conn) {
	e.mu.Lock()
	delete(e.clients, c)
	for id, owner := range e.learning {
		if owner == c {
			delete(e.learning, id)
		}
	}
	e.mu.Unlock()
}

type idParams struct {
	ID         string `json:"id"`
	Iface      string `json:"iface"`
	DeleteFile bool   `json:"deleteFile"`
}

type hashParams struct {
	ID     string `json:"id"`
	SHA256 string `json:"sha256"`
	MD5    string `json:"md5"`
}

type chooseParams struct {
	ID    string  `json:"id"`
	Files []bool  `json:"files"`
	Dir   string  `json:"dir"`
	VPN   *string `json:"vpn"` // answers the VPN question too, when the files were known with it
}

type pageParams struct {
	ID      string `json:"id"`
	PageURL string `json:"pageUrl"`
}

type resolvedParams struct {
	ID      string `json:"id"`
	Iface   string `json:"iface"`
	URL     string `json:"url"`
	Cookie  string `json:"cookie"`
	Referer string `json:"referer"`
	Error   string `json:"error"`
	Attempt string `json:"attempt"`
}

// passwordParams carry an archive's password: never logged.
type passwordParams struct {
	ID       string `json:"id"`
	Password string `json:"password"`
}

type sftpHostParams struct {
	Host string `json:"host"`
}

type sftpLoginParams struct {
	Host string `json:"host"`
	User string `json:"user"`
}

type addFilesParams struct {
	VPN string `json:"vpn"` // as for add
	Dir string `json:"dir"`
}

type folderParams struct {
	ID   string  `json:"id"`
	On   *bool   `json:"on"`
	Into *string `json:"into"` // the folder to extract into, confirmed by the user
	Keep *string `json:"keep"` // archive keeping: download.KeepAuto, KeepFree, KeepUntil or KeepAfter
}

type helloParams struct {
	UserAgent  string `json:"userAgent"`  // the extension's navigator.userAgent
	Version    string `json:"version"`    // the extension's version
	Browser    string `json:"browser"`    // the browser's exe, added by dms-host
	BrowserPID uint32 `json:"browserPID"` // the browser's process, added by dms-host
	Resolves   *bool  `json:"resolves"`   // can run a resolve; missing = yes (older builds)
}

type hello struct {
	Settings  Settings   `json:"settings"`
	State     StateEvent `json:"state"`
	Autostart bool       `json:"autostart"`
	Version   string     `json:"version"`
	Clash     bool       `json:"clash"` // the extension's version and the engine's may not work together
}

func decode[T any](raw json.RawMessage) (T, error) {
	var v T
	if len(raw) == 0 {
		return v, nil
	}
	err := json.Unmarshal(raw, &v)
	return v, err
}

// A handler is one method of the protocol: it decodes its own params.
type handler func(e *Engine, c *ipc.Conn, raw json.RawMessage) (any, error)

// on decodes the params once and runs f.
func on[P any](f func(e *Engine, c *ipc.Conn, p P) (any, error)) handler {
	return func(e *Engine, c *ipc.Conn, raw json.RawMessage) (any, error) {
		p, err := decode[P](raw)
		if err != nil {
			return nil, err
		}
		return f(e, c, p)
	}
}

// with is on for a method that doesn't need the calling client.
func with[P any](f func(e *Engine, p P) (any, error)) handler {
	return on(func(e *Engine, _ *ipc.Conn, p P) (any, error) { return f(e, p) })
}

// ack is with for a method that answers nothing but whether it worked.
func ack[P any](f func(e *Engine, p P) error) handler {
	return with(func(e *Engine, p P) (any, error) { return nil, f(e, p) })
}

// bare is a method with no params.
func bare(f func(e *Engine) (any, error)) handler {
	return func(e *Engine, _ *ipc.Conn, _ json.RawMessage) (any, error) { return f(e) }
}

// Params of the methods that have no struct of their own above.
type (
	limitParams struct {
		ID    string `json:"id"`
		Limit int64  `json:"limit"` // bytes per second, 0 = none
	}
	moveParams struct {
		ID     string `json:"id"`
		Before string `json:"before"` // "" = last
	}
	vpnParams struct {
		ID  string `json:"id"`
		VPN string `json:"vpn"`
	}
	dirParams struct {
		ID  string `json:"id"`
		Dir string `json:"dir"`
	}
	startParams struct {
		Start string `json:"start"`
	}
	importParams struct {
		Iface string `json:"iface"`
		Conf  string `json:"conf"`
	}
	piaParams struct {
		User   string  `json:"user"`
		Pass   string  `json:"pass"`
		Region *string `json:"region"`
	}
	piaRulesParams struct {
		Avoid  []string `json:"avoid"`
		Prefer []string `json:"prefer"`
	}
	portParams struct {
		Iface string `json:"iface"`
		Port  int    `json:"port"`
	}
	ifaceParams struct {
		Iface string `json:"iface"`
	}
	onParams struct {
		On bool `json:"on"`
	}
	hashParam struct {
		Hash string `json:"hash"`
	}
)

// jobCall is ack for a method on one download or torrent: an id that is in no
// row fails before f is asked.
func jobCall(f func(e *Engine, j queue.Entry, p idParams) (any, error)) handler {
	return with(func(e *Engine, p idParams) (any, error) {
		j, err := e.queue.Get(p.ID)
		if err != nil {
			return nil, err
		}
		return f(e, j, p)
	})
}

var errNotTorrent = errors.New("is not a torrent")

// getTorrent is for operations that need a torrent's swarm or file choices.
func (e *Engine) getTorrent(id string) (*torrent.Torrent, error) {
	j, err := e.queue.Get(id)
	if err != nil {
		return nil, err
	}
	t, ok := j.(*torrent.Torrent)
	if !ok {
		return nil, fmt.Errorf("%q %w", id, errNotTorrent)
	}
	return t, nil
}

// methods is the whole protocol: every method a client may call, and what it
// does. The extension's calls are checked against these names by
// extension/test/protocol.test.js, which reads the keys from this file.
var methods = map[string]handler{
	"hello": on(func(e *Engine, c *ipc.Conn, p helloParams) (any, error) { return e.hello(c, p), nil }),
	"frontBrowserWindow": func(e *Engine, c *ipc.Conn, raw json.RawMessage) (any, error) {
		return nil, e.frontBrowserWindow(c, raw, frontConnectedBrowser)
	},
	"getState": bare(func(e *Engine) (any, error) { return e.Snapshot(), nil }),
	// A client watches the list (gets every "state" event) until it says
	// unwatch; then it gets a small "badge" event instead. Watching again sends
	// the current state at once. docs/adr/0009.
	"watch":   on(func(e *Engine, c *ipc.Conn, _ struct{}) (any, error) { return nil, e.setWatching(c, true) }),
	"unwatch": on(func(e *Engine, c *ipc.Conn, _ struct{}) (any, error) { return nil, e.setWatching(c, false) }),
	// The exes of the browsers whose extension has said hello; setup ticks them.
	"extensionBrowsers": bare(func(e *Engine) (any, error) {
		e.mu.Lock()
		defer e.mu.Unlock()
		out := []string{}
		for _, cl := range e.clients {
			if cl.extension && cl.browser != "" {
				out = append(out, cl.browser)
			}
		}
		return out, nil
	}),
	// The browsers installed here, for the "add the extension" buttons.
	"installedBrowsers": bare(func(e *Engine) (any, error) {
		type view struct {
			Name     string `json:"name"`
			Exe      string `json:"exe"`
			Chromium bool   `json:"chromium"`
		}
		out := []view{}
		for _, b := range winutil.Browsers() {
			out = append(out, view{b.Name, b.Exe, b.Chromium})
		}
		return out, nil
	}),
	// Opens the store page of the extension in one of those browsers (only one of that list: the exe is not taken as given).
	"addExtension": on(func(e *Engine, _ *ipc.Conn, p struct {
		Exe string `json:"exe"`
	}) (any, error) {
		for _, b := range winutil.Browsers() {
			if strings.EqualFold(b.Exe, p.Exe) {
				return nil, winutil.OpenBrowserExact(b.Exe, install.ExtensionURL(b.Chromium))
			}
		}
		return nil, errors.New("not an installed browser")
	}),
	"add": on(func(e *Engine, c *ipc.Conn, p AddRequest) (any, error) {
		e.mu.Lock()
		if cl := e.clients[c]; cl != nil { // from an extension: its browser's
			p.Browser = cl.browser
			if p.UserAgent == "" {
				p.UserAgent = cl.userAgent
			}
		}
		e.mu.Unlock()
		if p.CheckDup && !p.Ask && p.File == "" { // an extension from before the questions
			if id := e.findDup(p); id != "" {
				return map[string]any{"id": id, "duplicate": true}, nil
			}
		}
		return e.addAsking(p)
	}),
	// The user's answer to a question a download was held back for (asks.go).
	"answerAsk": with(func(e *Engine, p struct {
		ID     string `json:"id"`
		Choice string `json:"choice"`
	}) (any, error) {
		return e.answerAsk(p.ID, p.Choice)
	}),
	"startNow": ack(func(e *Engine, p idParams) error { return e.queue.StartNow(p.ID) }),
	"pause":    jobCall(func(e *Engine, _ queue.Entry, p idParams) (any, error) { return nil, e.queue.Pause(p.ID) }),
	"resume":   jobCall(func(e *Engine, _ queue.Entry, p idParams) (any, error) { return nil, e.queue.Resume(p.ID) }),
	"remove":   jobCall(func(e *Engine, _ queue.Entry, p idParams) (any, error) { return nil, e.Remove(p.ID, p.DeleteFile) }),
	// Many at once: one pass and one save lock instead of a call per id. An id that is gone is skipped.
	"removeMany": on(func(e *Engine, _ *ipc.Conn, p struct {
		IDs        []string `json:"ids"`
		DeleteFile bool     `json:"deleteFile"`
	}) (any, error) {
		return nil, e.RemoveMany(p.IDs, p.DeleteFile)
	}),
	"retryLink": jobCall(func(e *Engine, _ queue.Entry, p idParams) (any, error) {
		d, err := e.get(p.ID)
		if err != nil {
			return nil, err
		}
		if d.RetryLink(p.Iface) {
			return nil, e.queue.Resume(p.ID)
		}
		return nil, nil
	}),
	"showInFolder": jobCall(func(e *Engine, j queue.Entry, _ idParams) (any, error) { return nil, winutil.ShowInFolder(j.Path()) }),
	"open": jobCall(func(e *Engine, j queue.Entry, _ idParams) (any, error) {
		if !j.Summary().Actions.Open {
			return nil, errors.New("only a finished download can be opened")
		}
		if runsAsProgram(j.Path()) && !confirmRun(filepath.Base(j.Path())) {
			return nil, nil
		}
		return nil, openFile(j.Path())
	}),
	"deleteFile": jobCall(func(e *Engine, j queue.Entry, p idParams) (any, error) {
		if !j.Summary().Actions.DeleteFile {
			return nil, errors.New("only a finished download's file can be deleted")
		}
		// Its own files only: a torrent's or Download as folder's folder can hold others'.
		err := j.DeleteFiles(recycleFile)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		return nil, e.Remove(p.ID, false) // the file is gone: so is its row
	}),
	"again": jobCall(func(e *Engine, j queue.Entry, _ idParams) (any, error) {
		s := j.Summary()
		if !s.Actions.Again {
			return nil, errors.New("only a finished download can be downloaded again")
		}
		id, err := e.Add(AddRequest{URL: s.URL, PageURL: s.PageURL})
		return map[string]string{"id": id}, err
	}),
	"setLimit": ack(func(e *Engine, p limitParams) error {
		d, err := e.get(p.ID)
		if err != nil {
			return err
		}
		d.SetLimit(p.Limit)
		return nil
	}),
	// The next tick starts by the new order.
	"move": ack(func(e *Engine, p moveParams) error { return e.queue.Move(p.ID, p.Before) }),
	"chooseFiles": ack(func(e *Engine, p chooseParams) error {
		t, err := e.getTorrent(p.ID)
		if err != nil {
			return err
		}
		dir, err := e.cleanDestination(p.Dir)
		if err != nil {
			return err
		}
		if p.VPN != nil && t.State().AskVPN {
			if t, err = e.chooseTorrentVPN(p.ID, *p.VPN); err != nil {
				return err
			}
		}
		return t.Choose(p.Files, dir)
	}),
	"setTorrentFiles": ack(func(e *Engine, p chooseParams) error {
		t, err := e.getTorrent(p.ID)
		if err != nil {
			return err
		}
		return t.SetFiles(p.Files)
	}),
	"torrentFiles": with(func(e *Engine, p idParams) (any, error) {
		j, err := e.queue.Get(p.ID)
		if err != nil {
			return nil, err
		}
		files := j.Files()
		if files == nil {
			files = []download.FileSummary{}
		}
		return files, nil
	}),
	"downloadLog": with(func(e *Engine, p idParams) (any, error) {
		j, err := e.queue.Get(p.ID)
		if err != nil {
			return nil, err
		}
		events := j.Log()
		if events == nil {
			events = []download.Event{} // torrents keep no log
		}
		return events, nil
	}),
	"chooseVpn": ack(func(e *Engine, p vpnParams) error {
		_, err := e.chooseTorrentVPN(p.ID, p.VPN)
		return err
	}),
	"pauseAll":  bare(func(e *Engine) (any, error) { e.PauseAll(); return nil, nil }),
	"resumeAll": bare(func(e *Engine) (any, error) { e.ResumeAll(); return nil, nil }),
	"setHashes": ack(func(e *Engine, p hashParams) error {
		d, err := e.get(p.ID)
		if err != nil {
			return err
		}
		return d.SetHashes(p.SHA256, p.MD5)
	}),
	"retryExtraction": ack(func(e *Engine, p idParams) error { return e.RetryExtraction(p.ID) }),
	"diagnostics":     with(func(e *Engine, p idParams) (any, error) { return e.Diagnostics(p.ID) }),
	"setFolder":       ack(func(e *Engine, p folderParams) error { return e.SetFolder(p.ID, p.On, p.Into, p.Keep) }),
	"trustHostKey": ack(func(e *Engine, p idParams) error {
		d, err := e.get(p.ID)
		if err != nil {
			return err
		}
		return d.TrustHostKey()
	}),
	"sftpLogins":        bare(func(e *Engine) (any, error) { return e.sftp.Logins(), nil }),
	"sftpHostKeys":      bare(func(e *Engine) (any, error) { return e.sftp.HostKeys(), nil }),
	"forgetSftpHostKey": ack(func(e *Engine, p sftpHostParams) error { return e.sftp.ForgetHostKey(p.Host) }),
	"removeSftpLogin":   ack(func(e *Engine, p sftpLoginParams) error { return e.sftp.RemoveLogin(p.Host, p.User) }),
	"setArchivePassword": ack(func(e *Engine, p passwordParams) error {
		d, err := e.get(p.ID)
		if err != nil {
			return err
		}
		return d.SetArchivePassword(p.Password)
	}),
	"pickFolder":     ack(func(e *Engine, p idParams) error { return e.PickFolder(p.ID) }),
	"pickSaveFolder": bare(func(e *Engine) (any, error) { e.PickSaveFolder(); return nil, nil }),
	"renameFile": ack(func(e *Engine, p struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}) error {
		return e.RenameFile(p.ID, p.Name)
	}),
	"setDir":  ack(func(e *Engine, p dirParams) error { return e.SetDir(p.ID, p.Dir) }),
	"pickDir": ack(func(e *Engine, p idParams) error { return e.PickDir(p.ID) }),
	"addFromFiles": ack(func(e *Engine, p addFilesParams) error {
		if err := e.allowDestination(p.Dir); err != nil {
			return err
		}
		e.AddFromFiles(p.VPN, p.Dir)
		return nil
	}),
	"browseFolder": with(func(e *Engine, p startParams) (any, error) {
		dir, err := e.BrowseFolder(p.Start)
		return map[string]string{"dir": dir}, err
	}),
	"setPageUrl": ack(func(e *Engine, p pageParams) error {
		d, err := e.get(p.ID)
		if err != nil {
			return err
		}
		d.SetPageURL(p.PageURL)
		return nil
	}),
	"checkLines":   bare(func(e *Engine) (any, error) { return e.CheckLines(netif.StunServer), nil }),
	"recordRecipe": ack(func(e *Engine, p idParams) error { return e.RecordRecipe(p.ID) }),
	"learnEnded": ack(func(e *Engine, p idParams) error {
		e.mu.Lock()
		delete(e.learning, p.ID)
		e.mu.Unlock()
		return nil
	}),
	"pageInfo":     ack(func(e *Engine, p pageInfo) error { e.gotPageInfo(p); return nil }),
	"recipes":      bare(func(e *Engine) (any, error) { return e.recipes.All(), nil }),
	"setRecipe":    on(func(e *Engine, c *ipc.Conn, p recipeParams) (any, error) { return nil, e.setRecipe(c, p) }),
	"stepBacks":    with(func(e *Engine, p stepBacksParams) (any, error) { return e.addStepBacks(p) }),
	"forgetRecipe": ack(func(e *Engine, p recipeParams) error { return e.setRecipe(nil, recipeParams{Host: p.Host}) }),
	"resolved": ack(func(e *Engine, p resolvedParams) error {
		return e.finishResolve(p, false, false)
	}),
	"resolveFailed": ack(func(e *Engine, p resolvedParams) error {
		return e.finishResolve(p, false, true)
	}),
	"getSettings": bare(func(e *Engine) (any, error) {
		e.mu.Lock()
		defer e.mu.Unlock()
		return e.settings.clone(), nil
	}),
	"setSettings": with(func(e *Engine, p settingsPatch) (any, error) {
		if err := p.validate(e); err != nil {
			return nil, err
		}
		return e.setSettings(p)
	}),
	"restoreSettings": bare(func(e *Engine) (any, error) { return e.restoreSettings() }),
	"openLog":         bare(func(e *Engine) (any, error) { return nil, openFile(filepath.Join(e.dir, "engine.log")) }),
	"openDataFolder":  bare(func(e *Engine) (any, error) { return nil, openFile(e.dir) }),
	"setInterface":    with(func(e *Engine, p ifacePatch) (any, error) { return e.setInterface(p) }),
	"importTunnel": ack(func(e *Engine, p importParams) error {
		if p.Iface == "" {
			return errors.New("no connection to carry the tunnel")
		}
		return e.vpn.Import(p.Iface, p.Conf)
	}),
	"setPia": ack(func(e *Engine, p piaParams) error {
		if p.Region != nil {
			if _, err := e.applySettings(func(s *Settings) { s.PIARegion = *p.Region }); err != nil {
				return err
			}
			e.vpn.SetPIARegion(*p.Region)
		}
		if p.User != "" {
			return e.vpn.SetPIA(strings.TrimSpace(p.User), p.Pass)
		}
		return nil
	}),
	"setPiaRules": ack(func(e *Engine, p piaRulesParams) error {
		avoid, err := cleanRegionList(p.Avoid)
		if err != nil {
			return err
		}
		prefer, err := cleanRegionList(p.Prefer)
		if err != nil {
			return err
		}
		if _, err := e.applySettings(func(s *Settings) { s.PIAAvoid, s.PIAPrefer = avoid, prefer }); err != nil {
			return err
		}
		e.vpn.SetPIARules(pia.Rules{Avoid: avoid, Prefer: prefer})
		return nil
	}),
	"clearPia":         bare(func(e *Engine) (any, error) { return nil, e.vpn.SetPIA("", "") }),
	"piaTunnelLimit":   bare(func(_ *Engine) (any, error) { return paths.MaxTunnelsPerInterface, nil }),
	"piaRegions":       bare(func(e *Engine) (any, error) { return e.piaRegions() }),
	"setForwardedPort": ack(func(e *Engine, p portParams) error { return e.setForwardedPort(p.Iface, p.Port) }),
	"removeTunnel":     ack(func(e *Engine, p ifaceParams) error { return e.removeTunnel(p.Iface) }),
	"forgetInterface":  ack(func(e *Engine, p idParams) error { return e.forgetInterface(p.ID) }),
	"refreshInterfaces": bare(func(e *Engine) (any, error) {
		e.refreshInterfaces()
		return nil, nil
	}),
	// Settings' "Keep all connected": Windows asks for administrator rights.
	"keepAllConnections": bare(func(e *Engine) (any, error) {
		if !keepAllBusy.CompareAndSwap(false, true) {
			return nil, errors.New("another administrator prompt is already open")
		}
		defer keepAllBusy.Store(false)
		if err := keepAllConnections(); err != nil {
			return nil, err
		}
		e.refreshInterfaces()
		return nil, nil
	}),
	"getAutostart":  bare(func(e *Engine) (any, error) { return winutil.Autostart(), nil }),
	"version":       bare(func(e *Engine) (any, error) { return Version, nil }),
	"checkUpdate":   bare(func(e *Engine) (any, error) { return e.updates.checkUpdateNow() }),
	"installUpdate": ack(func(e *Engine, _ struct{}) error { return e.updates.installUpdate() }),
	"setAutostart":  ack(func(e *Engine, p onParams) error { return winutil.SetAutostart(p.On) }),
	// An update asks before it has the engine quit.
	"restartCost": func(e *Engine, c *ipc.Conn, _ json.RawMessage) (any, error) {
		if e.fromExtension(c) {
			return nil, errNotForExtension
		}
		return e.RestartCost(), nil
	},
	"quit": func(e *Engine, c *ipc.Conn, _ json.RawMessage) (any, error) {
		if e.fromExtension(c) {
			return nil, errNotForExtension
		}
		// The caller waits for this process to exit before replacing or removing it:
		// it must have the pid before the tray can start the exit.
		return ipc.AfterReply{
			Result: map[string]int{"pid": os.Getpid()},
			Then:   func() { e.reqOnce.Do(func() { close(e.quitReq) }) },
		}, nil
	},
	// The name from before the Downloads window: an upgrade still calls the
	// old engine with it. (The engine also sends an openManager event, to the
	// extension, when the window can't open; two directions, one name.) Can go
	// one release after 0.x, when every engine in use has the window.
	"openManager": func(e *Engine, _ *ipc.Conn, raw json.RawMessage) (any, error) {
		p, _ := decode[hashParam](raw)
		e.OpenWindow(p.Hash)
		return nil, nil
	},
}

// keepAllConnections raises the UAC prompt; one at a time, so a flood of calls is not a flood of prompts. Tests replace it.
var (
	keepAllConnections = winutil.KeepAllConnections
	keepAllBusy        atomic.Bool
)

// maxUserAgent is the longest browser user agent the engine keeps.
const maxUserAgent = 1 << 10

// errNotForExtension answers the methods only the installer and the tray's
// own windows have a use for (docs/adr/0009).
var errNotForExtension = errors.New("not for the browser extension")

// fromExtension is whether c has said hello as the browser extension.
func (e *Engine) fromExtension(c *ipc.Conn) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	cl := e.clients[c]
	return cl != nil && cl.extension
}

// Call runs one method of the protocol for client c.
func (e *Engine) Call(c *ipc.Conn, method string, raw json.RawMessage) (any, error) {
	select {
	case <-e.quit:
		// Shutdown is saving and closing the parts a call would use.
		return nil, errors.New("the engine is shutting down")
	default:
	}
	h, ok := methods[method]
	if !ok {
		return nil, fmt.Errorf("unknown method %q", method)
	}
	res, err := h(e, c, raw)
	if err == nil && changesList[method] {
		e.requestSchedule() // a resume or a retry starts now, not at the next tick
		e.requestPush()
	}
	return res, err
}

// changesList are the methods whose result shows in the list: the clients get
// the state soon after one, not only at the next tick.
var changesList = map[string]bool{
	"add": true, "startNow": true, "pause": true, "resume": true, "remove": true, "removeMany": true,
	"retryLink": true, "deleteFile": true, "again": true, "setLimit": true, "move": true,
	"chooseFiles": true, "setTorrentFiles": true, "pauseAll": true, "resumeAll": true,
	"setHashes": true, "retryExtraction": true, "setFolder": true, "setDir": true, "renameFile": true,
	"setPageUrl": true, "setArchivePassword": true, "answerAsk": true,
}

// hello registers the caller as the browser extension and hands it anything it
// missed. The browser's user agent is kept for downloads added without one.
// The browser's exe is kept to open pages in that browser.
func (e *Engine) hello(c *ipc.Conn, p helloParams) any {
	if len(p.UserAgent) > maxUserAgent || strings.ContainsFunc(p.UserAgent, func(r rune) bool { return r < ' ' || r == 0x7f }) {
		p.UserAgent = "" // not a browser's: it would go out as a header
	}
	e.mu.Lock()
	first := false
	if cl := e.clients[c]; cl != nil {
		if cl.inProcess {
			p.Browser = "" // only dms-host's hello may name an exe the engine starts
			p.BrowserPID = 0
		}
		first = !cl.inProcess && e.settings.ExtensionSeen != Version // the window's own hello is no extension
		cl.extension, cl.browser, cl.userAgent = true, p.Browser, p.UserAgent
		cl.browserPID = p.BrowserPID
		cl.noResolve = p.Resolves != nil && !*p.Resolves
	}
	if p.UserAgent != "" {
		e.userAgent = p.UserAgent
	}
	if p.Browser != "" {
		e.browser = p.Browser
	}
	e.mu.Unlock()
	if first { // settingsMu comes before e.mu, so not under it; done before the answer, so a quit right after still has it
		if _, err := e.applySettings(func(s *Settings) { s.ExtensionSeen = Version }); err != nil {
			log.Printf("could not save that an extension connected: %v", err)
		}
	}
	// The settings the answer carries are taken after that save, so they are not older than what the save sent this connection.
	e.mu.Lock()
	h := hello{Settings: e.settings.clone(), State: e.snapshot, Version: Version, Clash: relver.Clash(Version, p.Version)}
	e.mu.Unlock()
	if h.Clash {
		log.Printf("the extension is v%s but the engine is v%s: they may not work together", p.Version, Version)
	}
	h.Autostart = winutil.Autostart()

	if c == nil {
		return h
	}
	return ipc.AfterReply{Result: h, Then: func() {
		// Serialize the post-reply refresh with saves so it queues in commit order.
		e.settingsMu.Lock()
		e.mu.Lock()
		s := e.settings.clone()
		e.mu.Unlock()
		c.Emit("settings", s)
		e.settingsMu.Unlock()

		// Read and queue pending requests together so a completed attempt
		// cannot be replayed after its replacement was sent.
		e.mu.Lock()
		for _, r := range e.resolves {
			if !r.Own && (r.Browser == "" || strings.EqualFold(r.Browser, p.Browser)) {
				c.Emit("resolve", r)
			}
		}
		e.mu.Unlock()
	}}
}
