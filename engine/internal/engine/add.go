package engine

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"downloadmanagersquared/engine/internal/download"
	"downloadmanagersquared/engine/internal/metalink"
	"downloadmanagersquared/engine/internal/netif"
	"downloadmanagersquared/engine/internal/paths"
	"downloadmanagersquared/engine/internal/torrent"
	"downloadmanagersquared/engine/internal/winutil"

	"golang.org/x/sys/windows"
)

func newID() string {
	b := make([]byte, 8)
	rand.Read(b)
	return hex.EncodeToString(b)
}

type AddRequest struct {
	URL       string `json:"url"`
	PageURL   string `json:"pageUrl"`
	Filename  string `json:"filename"`
	Cookie    string `json:"cookie"`
	Referer   string `json:"referer"`
	UserAgent string `json:"userAgent"`
	Torrent   bool   `json:"torrent"`  // the URL serves a .torrent file
	Metalink  bool   `json:"metalink"` // the URL serves a Metalink (.meta4)
	VPN       string `json:"vpn"`      // "off", "alongside" or "vpn"; "" = the default for its type
	Folder    *bool  `json:"folder"`   // Download as folder: on (asks for the folder), off, or nil for the default
	Dir       string `json:"dir"`      // the folder to save into; "" = the download folder (a torrent can still change it in its add step)
	Browser   string `json:"-"`        // the exe of the browser that sent it, known from its connection
	Checksum  string `json:"checksum"` // a SHA-256 or MD5 the finished file is checked against (one link only)
	File      string `json:"file"`     // a local .torrent or .meta4 file's bytes, base64: added in place of a link
	FileName  string `json:"fileName"` // the local file's name, which says what it is
	FilePath  string `json:"filePath"` // a .torrent or .meta4 file the browser saved (a page's blob: link): read in place of File
	KeyFile   string `json:"keyFile"`  // SFTP: a private key file to log in with, in place of a password in the link
	KeyPass   string `json:"keyPass"`  // its passphrase: never logged
	CheckDup  bool   `json:"checkDup"` // asks before adding a link already in the list (the Add box); the list's id comes back instead
	Ask       bool   `json:"ask"`      // with CheckDup: a link already in the list is held for the user's answer (asks.go) instead of answered with duplicate
	// CookieStore is the browser's cookie store (container) the download came from.
	CookieStore string `json:"cookieStore"`
	Private     bool   `json:"private"` // from a private window: kept in memory only, no state file

	login       download.Secret // the link's user:password, split off it: a .torrent or Metalink link sends it too
	answered    string          // the choice made for a held question
	replacePath string          // the path shown in a held file question
}

// cleanDir is a folder the user chose: "" (none), or an absolute path on a
// drive or a network share, that is not one Windows runs programs from.
func cleanDir(dir string) (string, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return "", nil
	}
	if !filepath.IsAbs(dir) || filepath.VolumeName(dir) == "" {
		return "", errors.New("not a folder: " + dir)
	}
	if err := refuseDir(dir); err != nil {
		return "", err
	}
	return filepath.Clean(dir), nil
}

// isDrivePath is whether p is an absolute path on a drive letter. Unlike
// winutil.LocalAbs it takes C:/x too: folders come from the user and the
// extension, and are cleaned before use; LocalAbs is for paths that are run or
// read from the registry, where only the plain C:\ form is taken.
func isDrivePath(p string) bool {
	v := filepath.VolumeName(p)
	return filepath.IsAbs(p) && len(v) == 2 && v[1] == ':' && (v[0]|0x20 >= 'a' && v[0]|0x20 <= 'z')
}

// isRemoteDrive is whether p's drive letter is mapped to a network share. A variable so a test can stub it.
var isRemoteDrive = func(p string) bool {
	root, err := windows.UTF16PtrFromString(filepath.VolumeName(p) + `\`)
	return err == nil && windows.GetDriveType(root) == windows.DRIVE_REMOTE
}

// isShare is whether p is on a network share (\\server\share), not a device path (\\?\, \\.\).
func isShare(p string) bool {
	v := filepath.VolumeName(p)
	return strings.HasPrefix(v, `\\`) && !strings.HasPrefix(v, `\\?`) && !strings.HasPrefix(v, `\\.`)
}

// localAdminShare is the drive path of an administrative share (\\host\C$\rest is
// C:\rest), whatever the host is called: this PC answers to localhost, a loopback
// address, its own name and any DNS alias Windows accepts for itself, and a name
// cannot tell which. So every X$ share gets the drive's protected-folder check,
// which also refuses a few folders of another PC's drive; nothing connects.
func localAdminShare(p string) (string, bool) {
	v := filepath.VolumeName(p) // \\host\share
	parts := strings.Split(strings.TrimPrefix(v, `\\`), `\`)
	if len(parts) != 2 {
		return "", false
	}
	rest := p[len(v):]
	if strings.EqualFold(parts[1], "ADMIN$") { // the Windows folder itself
		if root := os.Getenv("SystemRoot"); root != "" {
			return root + rest, true
		}
		return "", false
	}
	if len(parts[1]) != 2 || parts[1][1] != '$' || !isLetter(parts[1][0]) {
		return "", false
	}
	if rest == "" {
		rest = `\` // the share's root is the drive's root, not the drive-relative C:
	}
	return string(parts[1][0]) + ":" + rest, true
}

func isLetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }

// protectedFolders are the places a download must not go: a file there runs by
// itself (Startup) or belongs to the programs. A variable so a test can stub it.
var protectedFolders = func() []string {
	var out []string
	for _, id := range []*windows.KNOWNFOLDERID{windows.FOLDERID_Startup, windows.FOLDERID_CommonStartup,
		windows.FOLDERID_StartMenu, windows.FOLDERID_CommonStartMenu, windows.FOLDERID_ProgramFiles,
		windows.FOLDERID_ProgramFilesX86, windows.FOLDERID_Windows} {
		if p, err := windows.KnownFolderPath(id, 0); err == nil {
			out = append(out, p)
		}
	}
	if exe, err := os.Executable(); err == nil {
		out = append(out, filepath.Dir(exe))
	}
	return append(out, browserProfiles()...)
}

// browserProfiles are the folders the browsers keep their profiles in: a file
// written there (an extension, a prefs file) would change the browser.
func browserProfiles() []string {
	var out []string
	if roaming, err := windows.KnownFolderPath(windows.FOLDERID_RoamingAppData, 0); err == nil {
		for _, p := range []string{`Mozilla\Firefox\Profiles`, `librewolf\Profiles`, `zen\Profiles`, `Waterfox\Profiles`, `Opera Software`} {
			out = append(out, filepath.Join(roaming, p))
		}
	}
	if local, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0); err == nil {
		for _, p := range []string{`Google\Chrome\User Data`, `Microsoft\Edge\User Data`, `BraveSoftware\Brave-Browser\User Data`, `Chromium\User Data`, `Vivaldi\User Data`} {
			out = append(out, filepath.Join(local, p))
		}
	}
	return out
}

// ownDirs are the data folders of the engines opened: settings, state and
// the browser profiles (webview\, resolver-profile\) live in them, so a
// download must not go there either.
var (
	ownMu   sync.Mutex
	ownDirs []string
)

func addOwnDir(dir string) {
	ownMu.Lock()
	defer ownMu.Unlock()
	ownDirs = append(ownDirs, dir)
}

func removeOwnDir(dir string) {
	ownMu.Lock()
	defer ownMu.Unlock()
	if i := slices.Index(ownDirs, dir); i >= 0 {
		ownDirs = slices.Delete(ownDirs, i, i+1)
	}
}

// resolved is p with links and junctions followed as far as it exists and the
// rest appended as it is, so a link cannot hide where a folder really is.
func resolved(p string) string {
	p = filepath.Clean(p)
	rest := ""
	for {
		if r, err := winutil.RealPath(p); err == nil {
			return filepath.Join(r, rest)
		}
		parent := filepath.Dir(p)
		if parent == p {
			return filepath.Join(p, rest)
		}
		rest, p = filepath.Join(filepath.Base(p), rest), parent
	}
}

// refuseDir says why a download must not go into dir (shown to the user).
func refuseDir(dir string) error {
	if !filepath.IsAbs(dir) {
		return nil
	}
	if isShare(dir) {
		local, ok := localAdminShare(dir)
		if !ok {
			return nil // not resolved: that would connect to it, and a link on a share cannot reach a local folder
		}
		dir = local // \\localhost\C$\... is this PC's C:\..., Startup folder and all
	}
	if !isDrivePath(dir) {
		return errors.New("not a folder: " + dir)
	}
	if isRemoteDrive(dir) {
		return nil // a mapped share, as above: resolving waits on it at every start when it is off
	}
	d := strings.ToLower(resolved(dir))
	if under(d, protectedFolders()) {
		return errors.New("downloads cannot go into the Startup, Start Menu, program, Windows or a browser's profile folders: choose another folder")
	}
	ownMu.Lock()
	own := slices.Clone(ownDirs)
	ownMu.Unlock()
	if under(d, own) {
		return errors.New("downloads cannot go into DMS²'s own data folder: choose another folder")
	}
	return nil
}

// under: d (resolved, lower case) is one of roots or inside one, each root
// taken as given and with its links resolved.
func under(d string, roots []string) bool {
	for _, p := range roots {
		for _, q := range []string{p, resolved(p)} {
			q = strings.TrimSuffix(strings.ToLower(filepath.Clean(q)), `\`)
			if d == q || strings.HasPrefix(d, q+`\`) {
				return true
			}
		}
	}
	return false
}

func (e *Engine) Add(r AddRequest) (string, error) {
	r.URL = strings.TrimSpace(r.URL)
	var err error
	if r.Dir, err = e.cleanDestination(r.Dir); err != nil {
		return "", err
	}
	if r.FilePath != "" {
		// A browser-saved file is on a drive: a share or device path (\\.\pipe\x) would be opened at once.
		if !isDrivePath(r.FilePath) {
			return "", errors.New("that file could not be read")
		}
		if fi, err := os.Stat(r.FilePath); err != nil || !fi.Mode().IsRegular() {
			return "", errors.New("that file could not be read")
		}
		f, err := os.Open(r.FilePath)
		if err != nil {
			return "", errors.New("that file could not be read")
		}
		b, err := io.ReadAll(io.LimitReader(f, maxSmallFile+1))
		f.Close()
		if err != nil {
			return "", errors.New("that file could not be read")
		}
		r.File, r.FileName = base64.StdEncoding.EncodeToString(b), filepath.Base(r.FilePath)
	}
	if r.File != "" {
		return e.addLocalFile(r)
	}
	if strings.HasPrefix(r.URL, "magnet:") {
		id, err := e.addTorrent(torrent.State{Magnet: download.Secret(r.URL), Dir: r.Dir, Private: r.Private}, r.VPN)
		if err != nil {
			return "", fmt.Errorf("not a usable magnet link: %w", err)
		}
		return id, nil
	}
	scheme := download.SchemeOf(r.URL)
	var login download.Secret
	switch scheme {
	case download.SchemeSFTP:
		// Kept encrypted per host and user in the SFTP store, which later links with no login use too.
		var user, host string
		if r.URL, user, host, login, err = download.SplitSFTP(r.URL, strings.TrimSpace(r.KeyFile), r.KeyPass); err != nil {
			return "", err
		}
		r.KeyFile, r.KeyPass = "", ""
		if login == "" && e.sftp.Login(host, user) == "" {
			return "", errors.New("no saved login for " + user + "@" + host + ": add the link with a password (sftp://user:password@host/path) or a key file")
		}
		if login != "" {
			if err := e.sftp.SaveLogin(host, user, login); err != nil {
				return "", errors.New("could not save the login: " + err.Error())
			}
			login = ""
		}
	case download.SchemeFTP:
		// The password is kept encrypted apart from the link, which is saved and shown without it.
		if r.URL, login, err = download.SplitLogin(r.URL); err != nil {
			return "", err
		}
	default:
		if !strings.HasPrefix(r.URL, "http://") && !strings.HasPrefix(r.URL, "https://") {
			return "", errors.New("only http, https, ftp, ftps, sftp and magnet links are supported")
		}
		if u, perr := url.Parse(r.URL); perr == nil && u.User != nil {
			// An http(s) link's user:password is kept encrypted too, and sent as Basic auth.
			if r.URL, login, err = download.SplitLogin(r.URL); err != nil {
				return "", err
			}
		}
	}
	if r.UserAgent == "" {
		// Some servers drop clients with Go's default user agent: use the browser's.
		e.mu.Lock()
		r.UserAgent = e.userAgent
		e.mu.Unlock()
	}
	if r.UserAgent == "" {
		r.UserAgent = defaultUserAgent
	}
	r.login = login
	if scheme == download.SchemeHTTP && (r.Torrent || isTorrentURL(r.URL)) {
		return e.addTorrentURL(r)
	}
	if scheme == download.SchemeHTTP && (r.Metalink || isMetalinkURL(r.URL)) {
		return e.addMetalinkURL(r)
	}
	sha, md, err := download.ParseChecksum(r.Checksum)
	if err != nil {
		return "", err
	}
	e.mu.Lock()
	dir := cmp.Or(r.Dir, e.settings.ruleDir(r.URL, r.PageURL, nameOf(r)), e.settings.SaveDir)
	if err := e.settings.allowDestination(dir); err != nil {
		e.mu.Unlock()
		return "", err
	}
	st := download.State{
		VPN: paths.ParseMode(r.VPN, e.settings.VPNHTTP),
		ID:  newID(), URL: r.URL, PageURL: strings.TrimSpace(r.PageURL),
		Cookie: download.Secret(r.Cookie), Login: login, Referer: r.Referer, UserAgent: r.UserAgent, Browser: r.Browser,
		CookieStore: r.CookieStore, Private: r.Private, Dir: dir, Filename: download.SanitizeFilename(r.Filename),
		Size: -1, Status: download.StatusQueued, Added: time.Now(), SHA256: sha, MD5: md,
	}
	if r.answered == "replace" {
		name := nameOf(r)
		if filepath.Join(dir, name) != r.replacePath {
			e.mu.Unlock()
			return "", errors.New("the download destination changed: add the link again to confirm where to save it")
		}
		// The file the user was warned about, by that name: the server's own name for it may differ.
		st.Filename, st.Replace = name, r.replacePath
	}
	if st.Filename == "" {
		// A link that names a part of a split archive: known as one before it
		// starts, so its set can order its parts while they are still queued.
		if u, err := url.Parse(r.URL); err == nil {
			if name := download.SanitizeFilename(path.Base(u.Path)); name != "" {
				if _, _, ok := download.Splittable(name); ok {
					st.Filename = name
				}
			}
		}
	}
	switch {
	case r.Folder != nil && *r.Folder:
		// Switched on by hand: it asks where to extract (settled once the name
		// is known: only a .zip, .7z or .rar stays one).
		st.Folder = &download.Folder{On: true}
	case r.Folder == nil && e.settings.FolderDefault:
		// Settled once the name is known: only a .zip, .7z or .rar becomes one,
		// and its card then asks where to extract.
		st.Folder = &download.Folder{Auto: true}
	}
	e.mu.Unlock()
	e.queue.Add(download.New(e, st))
	e.requestSchedule()
	log.Printf("added %s", st.ID) // no URL: links are private
	return st.ID, nil
}

// nameOf is the file name a link most likely gets: the one sent, else the
// last part of the link's path ("" when it has none).
func nameOf(r AddRequest) string {
	if n := download.SanitizeFilename(r.Filename); n != "" {
		return n
	}
	if u, err := url.Parse(r.URL); err == nil {
		return download.SanitizeFilename(path.Base(u.Path))
	}
	return ""
}

// addLocalFile adds a .torrent or Metalink file the user picked or dropped,
// sent as base64 in r.File; what it is comes from r.FileName.
func (e *Engine) addLocalFile(r AddRequest) (string, error) {
	b, err := base64.StdEncoding.DecodeString(r.File)
	if err != nil || len(b) > maxSmallFile {
		return "", errors.New("that file could not be read")
	}
	switch strings.ToLower(filepath.Ext(r.FileName)) {
	case ".torrent":
		magnet, info, err := torrent.ParseFile(b)
		if err != nil {
			return "", err
		}
		return e.addTorrent(torrent.State{Magnet: download.Secret(magnet), Info: info, Dir: r.Dir, Private: r.Private}, r.VPN)
	case ".meta4", ".metalink":
		e.mu.Lock()
		m := paths.ParseMode(r.VPN, e.settings.VPNHTTP)
		e.mu.Unlock()
		r.Filename, r.URL = cmp.Or(r.Filename, r.FileName), ""
		return e.addMetalink(b, r, m)
	}
	return "", errors.New("only .torrent, .meta4 and .metalink files can be added")
}

// AddUnlessKnown adds r like Add, but a link already in the list is not added
// again: it answers that download's id with known true. Anything that adds
// links the user did not look at one by one (the tray's clipboard) uses it.
func (e *Engine) AddUnlessKnown(r AddRequest) (id string, known bool, err error) {
	if r.File == "" {
		if id := e.findDup(r); id != "" {
			return id, true, nil
		}
	}
	id, err = e.Add(r)
	return id, false, err
}

// findURL is the id of the download added from link, or "" when none. Query
// parameters that look like tokens don't count (linkKey).
func (e *Engine) findURL(link string) string {
	link = strings.TrimSpace(link)
	// Saved links have no login in them, so a link that has one is compared without it.
	switch download.SchemeOf(link) {
	case download.SchemeFTP:
		if c, _, err := download.SplitLogin(link); err == nil {
			link = c
		}
	case download.SchemeSFTP:
		if c, _, _, _, err := download.SplitSFTP(link, "", ""); err == nil {
			link = c
		}
	}
	key := linkKey(link)
	for _, d := range e.queue.List() {
		// Not Summary: it builds the whole row for every download.
		if s, ok := d.(interface{ SourceURL() string }); ok && linkKey(s.SourceURL()) == key {
			return d.ID()
		}
	}
	return ""
}

// findDup is the id of a download in the list, running or done, that adding r
// would only repeat: the same link, or, for a host that gives a new link every
// time, the same landing page and file name. "" when none.
func (e *Engine) findDup(r AddRequest) string {
	if id := e.findURL(r.URL); id != "" {
		return id
	}
	page, name := strings.TrimSpace(r.PageURL), nameOf(r)
	if page == "" || name == "" {
		return ""
	}
	for _, d := range e.queue.List() {
		if s, ok := d.(interface{ Landing() (string, string) }); ok {
			if p, n := s.Landing(); p != "" && linkKey(p) == linkKey(page) && strings.EqualFold(n, name) {
				return d.ID()
			}
		}
	}
	return ""
}

func isTorrentURL(u string) bool {
	p, err := url.Parse(u)
	return err == nil && strings.HasSuffix(strings.ToLower(p.Path), ".torrent")
}

func isMetalinkURL(u string) bool {
	p, err := url.Parse(u)
	return err == nil && strings.HasSuffix(strings.ToLower(p.Path), ".meta4")
}

const maxSmallFile = 16 << 20

// fetchSmallFile downloads a .torrent or .meta4 file (what) the way the browser would have.
func fetchSmallFile(ctx context.Context, c *http.Client, r AddRequest, what string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(netif.WithGuard(ctx, false), http.MethodGet, r.URL, nil) // a redirect to a private address is refused
	if err != nil {
		return nil, err
	}
	download.SetLogin(req, r.login)
	for k, v := range map[string]string{"Cookie": r.Cookie, "Referer": r.Referer, "User-Agent": r.UserAgent} {
		if v != "" {
			req.Header.Set(k, v)
		}
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the %s's server answered %s", what, resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxSmallFile+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxSmallFile {
		return nil, errors.New("too big for a " + what)
	}
	return b, nil
}

// addTorrentURL fetches a .torrent file through the main interface and adds it.
func (e *Engine) addTorrentURL(r AddRequest) (string, error) {
	// Fetched the way the torrent will run: under VPN only, through a tunnel.
	e.mu.Lock()
	m := paths.ParseMode(r.VPN, e.settings.VPNTorrent)
	ps := e.firstTunnelPathsLocked(m)
	e.mu.Unlock()
	if len(ps) == 0 {
		return "", errors.New("no connection to fetch the torrent file through")
	}
	b, err := fetchSmallFile(context.Background(), ps[0].Client, r, "torrent file")
	if err != nil {
		return "", err
	}
	magnet, info, err := torrent.ParseFile(b)
	if err != nil {
		return "", err
	}
	return e.addTorrent(torrent.State{Magnet: download.Secret(magnet), Info: info, Dir: r.Dir, Private: r.Private}, r.VPN)
}

// addMetalinkURL fetches a Metalink through the main interface and adds a
// download for each file in it, with its mirrors and checksums. Several files
// share a group. The ID returned is the first file's.
func (e *Engine) addMetalinkURL(r AddRequest) (string, error) {
	e.mu.Lock()
	m := paths.ParseMode(r.VPN, e.settings.VPNHTTP)
	e.mu.Unlock()
	ps := e.Paths(m)
	if len(ps) == 0 {
		return "", errors.New("no connection to fetch the Metalink through")
	}
	b, err := fetchSmallFile(context.Background(), ps[0].Client, r, "Metalink")
	if err != nil {
		return "", err
	}
	return e.addMetalink(b, r, m)
}

func (e *Engine) addMetalink(b []byte, r AddRequest, m paths.Mode) (string, error) {
	files, err := metalink.Parse(b)
	if err != nil {
		return "", err
	}
	group, name := "", ""
	if len(files) > 1 {
		group = newID()
		name = download.SanitizeFilename(r.Filename)
		if p, err := url.Parse(r.URL); err == nil && name == "" {
			name = download.SanitizeFilename(path.Base(p.Path))
		}
		name = strings.TrimSuffix(cmp.Or(name, "Metalink"), ".meta4")
	}
	e.mu.Lock()
	dir := cmp.Or(r.Dir, e.settings.SaveDir)
	if err := e.settings.allowDestination(dir); err != nil {
		e.mu.Unlock()
		return "", err
	}
	var ids []string
	var ds []*download.Download
	for _, f := range files {
		st := download.State{
			VPN: m, ID: newID(), URL: f.URLs[0], UserAgent: r.UserAgent, Browser: r.Browser,
			Dir: dir, Filename: download.SanitizeFilename(path.Base(f.Name)),
			Size: -1, MetaSize: f.Size, SHA256: f.SHA256, MD5: f.MD5,
			Status: download.StatusQueued, Added: time.Now(), Group: group, GroupName: name, Private: r.Private,
		}
		// No cookie or referer: they were the Metalink site's, not the mirrors'.
		for i, u := range f.URLs {
			if i < download.MaxMirrors {
				st.Mirrors = append(st.Mirrors, download.Mirror{URL: u, Guard: true}) // the Metalink named every one, the first too, so none may reach a private address
			}
		}
		if st.SHA256 == "" && st.MD5 == "" && e.settings.FolderDefault {
			st.Folder = &download.Folder{Auto: true}
		}
		ids = append(ids, st.ID)
		ds = append(ds, download.New(e, st))
	}
	e.mu.Unlock()
	for _, d := range ds {
		e.queue.Add(d)
	}
	e.requestSchedule()
	log.Printf("added Metalink: %d downloads", len(ids))
	return ids[0], nil
}

// afterTorrentScan is a test seam between addTorrent's scan and insert; nil in production.
var afterTorrentScan func()

// addTorrent adds a torrent that waits for the user's choice of files, under
// VPN mode vpn ("" = the default for torrents).
func (e *Engine) addTorrent(st torrent.State, vpn string) (string, error) {
	e.mu.Lock()
	st.Dir = cmp.Or(st.Dir, e.settings.SaveDir)
	if err := e.settings.allowDestination(st.Dir); err != nil {
		e.mu.Unlock()
		return "", err
	}
	st.VPN = paths.ParseMode(vpn, e.settings.VPNTorrent)
	// About to join the swarm on the bare connection, unasked: suggest a VPN first.
	st.AskVPN = vpn == "" && st.VPN == paths.Off
	e.mu.Unlock()
	st.ID, st.Choose, st.Added = newID(), true, time.Now()
	t, err := e.session(st.VPN).Add(st)
	if err != nil {
		return "", err
	}
	// One row per torrent: a second one would share the swarm's torrent with the
	// first, and pausing or removing either would stop or delete both. Scan and
	// insert are one step, so two concurrent adds of one torrent cannot both miss.
	e.torrentAdd.Lock()
	defer e.torrentAdd.Unlock()
	hash := t.InfoHash()
	for _, d := range e.queue.List() {
		if d.InfoHash() == hash {
			return d.ID(), nil
		}
	}
	if afterTorrentScan != nil {
		afterTorrentScan()
	}
	t.Start() // learn the files for the add step, without waiting for a slot
	e.queue.Add(t)
	e.requestSchedule()
	log.Printf("added torrent %s", t.ID())
	return t.ID(), nil
}
