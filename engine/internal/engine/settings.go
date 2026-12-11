package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	mrand "math/rand/v2"
	"net"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"downloadmanagersquared/engine/internal/atomicfile"
	"downloadmanagersquared/engine/internal/download"
	"downloadmanagersquared/engine/internal/paths"
	"downloadmanagersquared/engine/internal/queue"
	"downloadmanagersquared/engine/internal/winutil"
)

type IfaceSettings struct {
	Name          string `json:"name,omitempty"`    // last seen Windows name, for display while absent
	Label         string `json:"label,omitempty"`   // the name the user gave it; shown instead of Name
	Enabled       *bool  `json:"enabled,omitempty"` // nil: default (on unless VPN)
	Connections   int    `json:"connections,omitempty"`
	Upload        *bool  `json:"upload,omitempty"`        // nil: default (on)
	UploadLimit   int64  `json:"uploadLimit,omitempty"`   // bytes per second, 0 = none
	DownloadLimit int64  `json:"downloadLimit,omitempty"` // bytes per second, 0 = none
	Color         *int   `json:"color,omitempty"`         // palette index 0..colorCount-1 the pages show it in; nil: not given yet
	PIATunnels    int    `json:"piaTunnels,omitempty"`    // 0 = one tunnel
	PIARegion     string `json:"piaRegion,omitempty"`     // its PIA tunnel's region; "": PIA's own setting; "auto": one no other tunnel uses
	Hidden        bool   `json:"hidden,omitempty"`        // folded away on the pages and never used
	TunnelColor   *int   `json:"tunnelColor,omitempty"`   // palette index its VPN tunnel is shown in; nil: not given yet
}

// untouched says the user changed nothing on an interface: all it has is the
// name Windows gave it and the colour DMS² did.
func (is *IfaceSettings) untouched() bool {
	return is.Label == "" && is.Enabled == nil && is.Connections == 0 && is.Upload == nil && is.UploadLimit == 0 && is.DownloadLimit == 0 && is.PIARegion == "" && is.PIATunnels == 0 && !is.Hidden
}

// colorCount is how many colours the pages' palette has (ui.css --c0 …).
const colorCount = 6

// assignColors gives each of ids (in the order they are to be served) that has
// no colour yet the lowest palette index no other known interface uses, and says
// whether it gave any. Colours are kept so one never changes when another
// interface turns up; with every colour taken, the least used one is shared.
func (s *Settings) assignColors(ids []string) bool {
	used := s.usedColors()
	changed := false
	for _, id := range ids {
		is := s.Interfaces[id]
		if is == nil || is.Color != nil {
			continue
		}
		c := 0
		for i, n := range used {
			if n < used[c] {
				c = i
			}
		}
		used[c]++
		is.Color, changed = &c, true
	}
	return changed
}

// usedColors counts how many interfaces and tunnels are shown in each colour.
func (s *Settings) usedColors() (used [colorCount]int) {
	for _, is := range s.Interfaces {
		for _, c := range []*int{is.Color, is.TunnelColor} {
			if c != nil {
				used[*c]++
			}
		}
	}
	return used
}

// assignTunnelColors gives each interface of ifaces whose tunnel has no colour
// yet the least used one, so a tunnel looks unlike every connection while a
// colour is free, and keeps it: adding or removing a connection never moves it.
// It says whether it gave any.
func (s *Settings) assignTunnelColors(ifaces []string) bool {
	used := s.usedColors()
	changed := false
	for _, id := range ifaces {
		is := s.Interfaces[id]
		if is == nil {
			is = &IfaceSettings{}
			s.Interfaces[id] = is
		}
		if is.TunnelColor != nil {
			continue
		}
		c := 0
		for i, n := range used {
			if n < used[c] {
				c = i
			}
		}
		used[c]++
		is.TunnelColor, changed = &c, true
	}
	return changed
}

// The speedUnit setting's two values.
const (
	SpeedBytes = "MBps"
	SpeedBits  = "Mbps"
)

type Settings struct {
	Interfaces         map[string]*IfaceSettings `json:"interfaces"`
	MainInterface      string                    `json:"mainInterface" patch:"true"`                      // "" = Windows default route
	ThresholdBytes     int64                     `json:"thresholdBytes" patch:"true" default:"100000000"` // 100 MB, shown in MB on the settings page
	ShowCapturePopup   bool                      `json:"showCapturePopup" patch:"true" default:"true"`
	SaveDir            string                    `json:"saveDir" patch:"true"`
	MaxParallel        int                       `json:"maxParallel" patch:"true" default:"1"`
	UploadLimit        int64                     `json:"uploadLimit,omitempty" patch:"true"`   // across every interface, bytes per second, 0 = none
	DownloadLimit      int64                     `json:"downloadLimit,omitempty" patch:"true"` // the same
	ETAWindowSec       int                       `json:"etaWindowSec" patch:"true" default:"60"`
	DefaultConnections int                       `json:"defaultConnections" patch:"true" default:"4"`
	SeedRatio          float64                   `json:"seedRatio" patch:"true" default:"1"`      // seed a torrent until uploaded/size reaches this; 0 = don't seed
	PeersPerLine       int                       `json:"peersPerLine" patch:"true" default:"100"` // connected peers a torrent may have per line it uses
	SlotlessTorrents   int                       `json:"slotlessTorrents" patch:"true"`           // seeding torrents and metadata fetches in the swarm at once; the rest wait
	TorrentPort        int                       `json:"torrentPort" patch:"true"`                // where peers connect in, on every interface; picked once
	VPNHTTP            paths.Mode                `json:"vpnHttp" patch:"true"`                    // VPN mode an HTTP download gets unless chosen when added
	VPNTorrent         paths.Mode                `json:"vpnTorrent" patch:"true"`                 // the same for a torrent; each new torrent asks first
	PIARegion          string                    `json:"piaRegion"`                               // "" = the lowest latency
	PIAAvoid           []string                  `json:"piaAvoid,omitempty"`                      // region IDs or countries (two letters) a tunnel never picks by itself
	PIAPrefer          []string                  `json:"piaPrefer,omitempty"`                     // the ones it picks first, the rest when these have no free place
	VPNProvider        string                    `json:"vpnProvider" patch:"true"`                // the settings page's provider choice: "", "conf" or "pia"
	NotifyDone         bool                      `json:"notifyDone" patch:"true" default:"true"`  // a balloon when a download finishes or fails
	KeepAwake          bool                      `json:"keepAwake" patch:"true" default:"true"`   // Windows stays awake while a download runs
	SpeedUnit          string                    `json:"speedUnit" patch:"true"`                  // how speeds and limits are shown: SpeedBytes (MB/s) or SpeedBits (Mbit/s); stored limits are bytes per second either way
	IPv6               bool                      `json:"ipv6" patch:"true"`                       // Enable IPv6 (experimental); off: IPv4 only, no AAAA lookups, no IPv6 sockets
	NeverCapture       []string                  `json:"neverCapture" patch:"true"`               // sites (host names) whose downloads the browser keeps; the extension checks it
	FolderRules        []FolderRule              `json:"folderRules" patch:"true"`                // where downloads of an extension or a site are saved, unless added with a folder; the first rule that fits wins
	NetworkShares      []string                  `json:"networkShares"`                           // roots approved through the native picker
	OnExists           string                    `json:"onExists" patch:"true"`                   // a download whose file is already there: OnExistsRename (default), OnExistsOverwrite, OnExistsSkip or OnExistsAsk
	AlwaysCapture      []string                  `json:"alwaysCapture" patch:"true"`              // sites (host names) whose downloads come to DMS² whatever thresholdBytes says; the extension checks it
	Theme              string                    `json:"theme" patch:"true"`                      // "" = follow the system, "light" or "dark"
	QueueWindow        queue.Week                `json:"queueWindow" patch:"true"`                // per weekday when the queue runs; none set = always

	// Download as folder
	FolderDefault  bool     `json:"folderDefault" patch:"true"`                // new .zip, .7z and .rar downloads are one, asking where to extract
	PartsParallel  bool     `json:"partsParallel" patch:"true" default:"true"` // a split archive's parts download at once even where that keeps more on disk
	ArchiveKeeping string   `json:"archiveKeeping" patch:"true"`               // what one does with its archive unless chosen for it: download.KeepAuto, KeepFree, KeepUntil or KeepAfter (ADR 0007)
	FolderDirs     []string `json:"folderDirs,omitempty"`                      // the folders last extracted into, newest first: Change… offers them

	// The pages' accent color, "#rrggbb": the one chosen, else Firefox's
	// theme's as the extension last saw it, else the pages' own.
	Accent      string `json:"accent,omitempty" patch:"true"`      // "" = follow Firefox
	ThemeAccent string `json:"themeAccent,omitempty" patch:"true"` // "" = Firefox's theme has none
	// How much of the accent the pages' surfaces take: 0 is neutral grey, 50 the most.
	Tint int `json:"tint,omitempty" patch:"true"`

	// How much engine.log leaves out of what is the user's own (logprivacy):
	// "" standard, "off" nothing, "strict" the sites and every file name too.
	LogPrivacy string `json:"logPrivacy,omitempty" patch:"true"`

	// What the downloads page remembers, shared by the popup and the window.
	DismissedUpdate string   `json:"dismissedUpdate,omitempty" patch:"true"` // the release whose "is available" note was closed
	SeenVersion     string   `json:"seenVersion,omitempty" patch:"true"`     // the engine version whose "Updated to" note was last closed
	FoldedSections  []string `json:"foldedSections,omitempty" patch:"true"`  // list sections folded away

	// The engine used without browser integration: no note asks to add the extension.
	NoExtension bool `json:"noExtension,omitempty" patch:"true"`
	// The engine version an extension connected to: the user knows it exists, so the window doesn't offer it again
	// until an update changes the version (set by the engine, not a setting).
	ExtensionSeen string `json:"extensionSeen,omitempty"`
	// The first resolve said why browser windows open (set by the engine, not a setting).
	ResolverExplained bool `json:"resolverExplained,omitempty"`
}

// settingsFields derives the RPC's optional fields from the explicit write
// permissions on Settings. Using the JSON decoder for that struct preserves
// its handling of field names, duplicate members and null values.
var settingsFields = describeSettings()

type settingsDescription struct {
	defaults Settings
	patch    reflect.Type
	indices  []int // corresponding Settings index for each writable patch field
}

func describeSettings() settingsDescription {
	var d settingsDescription
	var patch []reflect.StructField
	settings := reflect.ValueOf(&d.defaults).Elem()
	for i := 0; i < settings.NumField(); i++ {
		f := settings.Type().Field(i)
		if literal, ok := f.Tag.Lookup("default"); ok {
			if err := json.Unmarshal([]byte(literal), settings.Field(i).Addr().Interface()); err != nil {
				panic(fmt.Errorf("default for setting %s: %w", f.Name, err))
			}
		}
		if f.Tag.Get("patch") == "true" {
			tag, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			patch = append(patch, reflect.StructField{
				Name: f.Name, Type: reflect.PointerTo(f.Type), Tag: reflect.StructTag(fmt.Sprintf("json:%q", tag)),
			})
			d.indices = append(d.indices, i)
		}
	}
	patch = append(patch, reflect.StructField{
		Name: "ForgetNetworkShare", Type: reflect.TypeFor[string](), Tag: `json:"forgetNetworkShare"`,
	})
	d.patch = reflect.StructOf(patch)
	return d
}

type settingsPatch struct {
	fields reflect.Value // the decoded struct, or an invalid Value for absent params
}

func (p *settingsPatch) UnmarshalJSON(data []byte) error {
	fields := reflect.New(settingsFields.patch)
	if err := json.Unmarshal(data, fields.Interface()); err != nil {
		if typeErr, ok := err.(*json.UnmarshalTypeError); ok {
			if typeErr.Type == settingsFields.patch {
				typeErr.Type = reflect.TypeFor[settingsPatch]()
			} else if typeErr.Struct == "" && typeErr.Field != "" {
				typeErr.Struct = "settingsPatch"
			}
		}
		return err
	}
	p.fields = fields.Elem()
	return nil
}

func (p settingsPatch) has(field string) bool {
	return p.fields.IsValid() && !p.fields.FieldByName(field).IsNil()
}

func (p settingsPatch) validate(e *Engine) error {
	if p.has("SaveDir") {
		dir := p.fields.FieldByName("SaveDir").Elem().String()
		if err := e.allowDestination(dir); err != nil {
			return err
		}
		if err := checkSaveDir(dir); err != nil {
			return err
		}
	}
	if p.has("FolderRules") {
		for _, rule := range p.fields.FieldByName("FolderRules").Elem().Interface().([]FolderRule) {
			if err := e.allowDestination(rule.Dir); err != nil {
				return err
			}
		}
	}
	return nil
}

func (p settingsPatch) merge(s *Settings) {
	if !p.fields.IsValid() {
		return
	}
	if path := p.fields.FieldByName("ForgetNetworkShare").String(); path != "" {
		root := shareRoot(path)
		s.NetworkShares = slices.DeleteFunc(s.NetworkShares, func(share string) bool { return share == root })
	}
	settings := reflect.ValueOf(s).Elem()
	for i, index := range settingsFields.indices {
		value := p.fields.Field(i)
		if value.IsNil() {
			continue
		}
		dst := settings.Field(index)
		value = value.Elem()
		if mode, ok := dst.Addr().Interface().(*paths.Mode); ok {
			*mode = paths.ParseMode(value.String(), *mode)
		} else {
			dst.Set(value)
		}
	}
}

// clone is a copy that shares nothing with s, to read (and encode) after the
// engine's lock is released: encoding the engine's own map while an interface
// is added to it would stop the process.
func (s Settings) clone() Settings {
	ifs := make(map[string]*IfaceSettings, len(s.Interfaces))
	for id, is := range s.Interfaces {
		c := *is
		ifs[id] = &c
	}
	s.Interfaces = ifs
	s.FolderDirs = slices.Clone(s.FolderDirs)
	s.NeverCapture = slices.Clone(s.NeverCapture)
	s.AlwaysCapture = slices.Clone(s.AlwaysCapture)
	s.FolderRules = slices.Clone(s.FolderRules)
	s.NetworkShares = slices.Clone(s.NetworkShares)
	s.FoldedSections = slices.Clone(s.FoldedSections)
	return s
}

var hexColor = regexp.MustCompile(`^#[0-9a-f]{6}$`)

// pickTorrentPort draws ports from pick until one can be bound: Windows
// reserves ranges (Hyper-V, dynamic port exclusions) where a listen is
// refused, which would leave torrents with outgoing peers only for good. After
// 50 refusals it keeps the last, as before.
func pickTorrentPort(pick func() int) int {
	p := pick()
	for i := 0; i < 50 && !bindable(p); i++ {
		p = pick()
	}
	return p
}

// probeHost is the address bindable probes; tests set loopback so no probe
// listens on a real interface (a Windows Firewall prompt nobody can answer).
var probeHost = "0.0.0.0"

// bindable: TCP and UDP can both listen on port p on every address now.
func bindable(p int) bool {
	addr := fmt.Sprintf("%s:%d", probeHost, p)
	l, err := net.Listen("tcp4", addr)
	if err != nil {
		return false
	}
	l.Close()
	u, err := net.ListenPacket("udp4", addr)
	if err != nil {
		return false
	}
	u.Close()
	return true
}

// maxRecentFolders is how many folders extracted into are remembered.
const maxRecentFolders = 5

// useFolder puts dir, a folder just extracted into, at the front of the recent
// ones. It is not where the next one goes: each asks, starting at the Save folder.
func (s *Settings) useFolder(dir string) {
	recent := []string{dir}
	for _, d := range s.FolderDirs {
		if !strings.EqualFold(d, dir) && len(recent) < maxRecentFolders {
			recent = append(recent, d)
		}
	}
	s.FolderDirs = recent
}

func defaultSettings() Settings {
	s := settingsFields.defaults
	s.Interfaces = map[string]*IfaceSettings{}
	s.SaveDir = winutil.DownloadsFolder()
	s.ArchiveKeeping = download.KeepAuto
	s.SlotlessTorrents = queue.MaxSlotless
	s.SpeedUnit = SpeedBytes
	s.VPNHTTP, s.VPNTorrent = paths.Off, paths.Off
	return s
}

func (s *Settings) normalize() {
	d := defaultSettings()
	s.Tint = min(max(s.Tint, 0), 50)
	if s.LogPrivacy != "off" && s.LogPrivacy != "strict" {
		s.LogPrivacy = ""
	}
	if s.Interfaces == nil {
		s.Interfaces = map[string]*IfaceSettings{}
	}
	if s.ThresholdBytes <= 0 {
		s.ThresholdBytes = d.ThresholdBytes
	}
	s.normalizeShares()
	if s.SaveDir == "" || s.unapprovedKnownShare(s.SaveDir) || refuseDir(s.SaveDir) != nil { // a planted file can name a device or the Startup folder
		s.SaveDir = d.SaveDir
	}
	s.MaxParallel = min(max(s.MaxParallel, 1), 16)
	s.UploadLimit, s.DownloadLimit = max(s.UploadLimit, 0), max(s.DownloadLimit, 0)
	if s.ETAWindowSec < 5 {
		s.ETAWindowSec = d.ETAWindowSec
	}
	s.ETAWindowSec = min(s.ETAWindowSec, 3600)
	if s.DefaultConnections < 1 {
		s.DefaultConnections = d.DefaultConnections
	}
	s.DefaultConnections = min(s.DefaultConnections, 32)
	s.SeedRatio = min(max(s.SeedRatio, 0), 100)
	if s.PeersPerLine < 1 {
		s.PeersPerLine = d.PeersPerLine
	}
	s.PeersPerLine = min(max(s.PeersPerLine, 10), 500)
	if s.SlotlessTorrents < 1 {
		s.SlotlessTorrents = d.SlotlessTorrents
	}
	s.SlotlessTorrents = min(s.SlotlessTorrents, 1000)
	if !download.KeepChoice(s.ArchiveKeeping) { // put back one that isn't a choice
		s.ArchiveKeeping = d.ArchiveKeeping
	}
	s.VPNHTTP = paths.ParseMode(string(s.VPNHTTP), d.VPNHTTP)
	s.VPNTorrent = paths.ParseMode(string(s.VPNTorrent), d.VPNTorrent)
	if s.SpeedUnit != SpeedBits { // put back one that isn't a choice
		s.SpeedUnit = SpeedBytes
	}
	switch s.VPNProvider {
	case "", "conf", "pia":
	default:
		s.VPNProvider = ""
	}
	for _, c := range []*string{&s.Accent, &s.ThemeAccent} {
		if *c = strings.ToLower(*c); !hexColor.MatchString(*c) {
			*c = ""
		}
	}
	if s.Theme != "light" && s.Theme != "dark" {
		s.Theme = ""
	}
	s.NeverCapture = cleanHosts(s.NeverCapture)
	s.AlwaysCapture = cleanHosts(s.AlwaysCapture)
	s.FolderRules = slices.DeleteFunc(s.FolderRules, func(r FolderRule) bool { return s.unapprovedKnownShare(r.Dir) })
	s.FolderRules = cleanFolderRules(s.FolderRules) // drop the ones that are no rule
	s.FolderDirs = slices.DeleteFunc(s.FolderDirs, func(path string) bool { return s.unapprovedKnownShare(path) })
	switch s.OnExists {
	case OnExistsOverwrite, OnExistsSkip, OnExistsAsk:
	default: // put back one that isn't a choice
		s.OnExists = OnExistsRename
	}
	for i, sp := range s.QueueWindow {
		if _, _, ok := sp.Valid(); !ok { // clear a day that is no window
			s.QueueWindow[i] = queue.Span{}
		}
	}
	if s.TorrentPort < 1024 || s.TorrentPort > 65535 { // pick another when out of range
		s.TorrentPort = pickTorrentPort(func() int { return 20000 + mrand.IntN(40000) })
	}
	for id, is := range s.Interfaces {
		if is == nil {
			delete(s.Interfaces, id)
			continue
		}
		if is.PIATunnels <= 1 {
			is.PIATunnels = 0
		} else {
			is.PIATunnels = paths.TunnelCount(is.PIATunnels)
		}
		if is.Connections != 0 { // 0 = use DefaultConnections
			is.Connections = min(max(is.Connections, 1), 32)
		}
		if is.Color != nil && (*is.Color < 0 || *is.Color >= colorCount) {
			is.Color = nil // assigned again when the interface is next seen
		}
		if is.TunnelColor != nil && (*is.TunnelColor < 0 || *is.TunnelColor >= colorCount) {
			is.TunnelColor = nil
		}
		is.UploadLimit, is.DownloadLimit = max(is.UploadLimit, 0), max(is.DownloadLimit, 0)
	}
}

// loadSettings reads the settings. An unreadable file (any read or parse
// error) is set aside as settings.json.broken and the defaults are used.
func loadSettings(path string) (s Settings, broken bool) {
	s = defaultSettings()
	b, err := atomicfile.ReadCapped(path, maxStateFile)
	if errors.Is(err, os.ErrNotExist) {
		s.normalize()
		return s, false
	}
	if err == nil {
		err = json.Unmarshal(b, &s)
	}
	if err != nil {
		log.Printf("settings unreadable, set aside: %v", err)
		setAside(path)
		s = defaultSettings()
	}
	s.normalize()
	return s, err != nil
}

// setAside renames an unreadable engine file to <name>.broken, replacing an
// older one, so the user can still look at it.
func setAside(path string) {
	if err := os.Rename(path, path+".broken"); err != nil {
		log.Printf("setting aside %s: %v", path, err)
	}
}

// cookieValue is a "cookie" member's string value, also one cut off by the end
// of a damaged file.
var cookieValue = regexp.MustCompile(`("cookie"\s*:\s*)"(?:[^"\\]|\\.)*(?:"|\\?$)`)

// withoutCookies blanks every cookie value in a saved download, readable or
// encrypted, as far as the damaged text still shows one.
func withoutCookies(b []byte) []byte {
	return cookieValue.ReplaceAll(b, []byte(`${1}""`))
}

// setAsideWithoutCookies sets aside an unreadable download state like
// setAside, keeping the rest to look at but none of its cookies.
func setAsideWithoutCookies(path string, b []byte) {
	if b == nil {
		setAside(path)
		return
	}
	if err := atomicfile.Write(path+".broken", withoutCookies(b), 0o600); err != nil {
		log.Printf("setting aside %s: %v", path, err)
		return
	}
	if err := os.Remove(path); err != nil {
		log.Printf("setting aside %s: %v", path, err)
	}
}

// cleanHosts is the sites as host names: lower case, without a scheme, path,
// port or leading "www.", each once. Never nil, so it is stored as [].
func cleanHosts(in []string) []string {
	out := []string{}
	for _, h := range in {
		h = strings.ToLower(strings.TrimSpace(h))
		if _, rest, ok := strings.Cut(h, "://"); ok {
			h = rest
		}
		h, _, _ = strings.Cut(h, "/")
		h, _, _ = strings.Cut(h, ":")
		h = strings.TrimPrefix(strings.Trim(h, "."), "www.")
		if h != "" && !slices.Contains(out, h) {
			out = append(out, h)
		}
	}
	return out
}

// checkSaveDir says why dir cannot be the download folder: it must exist and
// accept a new file.
func checkSaveDir(dir string) error {
	if strings.TrimSpace(dir) == "" {
		//lint:ignore ST1005 shown to the user as is
		return errors.New("Enter a folder")
	}
	// cleanDir, not refuseDir alone: C: or \ is the current folder's drive, which is the engine's own
	if _, err := cleanDir(dir); err != nil {
		return err
	}
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		//lint:ignore ST1005 as above
		return errors.New("That folder does not exist")
	}
	f, err := os.CreateTemp(dir, ".dms-write-test-*")
	if err != nil {
		return errors.New("DMS² cannot write to that folder")
	}
	f.Close()
	os.Remove(f.Name())
	return nil
}

// restored is s with the settings page's choices back at their defaults. Kept:
// the connections, the main one, the VPN, IPv6, the torrent port and what the
// downloads page remembers: they are not on that page, or were set up by hand.
func (s Settings) restored() Settings {
	d := defaultSettings()
	d.Interfaces, d.MainInterface = s.Interfaces, s.MainInterface
	d.VPNHTTP, d.VPNTorrent, d.VPNProvider, d.PIARegion = s.VPNHTTP, s.VPNTorrent, s.VPNProvider, s.PIARegion
	d.PIAAvoid, d.PIAPrefer = s.PIAAvoid, s.PIAPrefer
	d.IPv6, d.TorrentPort = s.IPv6, s.TorrentPort
	d.ThemeAccent, d.DismissedUpdate, d.SeenVersion, d.FoldedSections, d.NoExtension, d.ExtensionSeen = s.ThemeAccent, s.DismissedUpdate, s.SeenVersion, s.FoldedSections, s.NoExtension, s.ExtensionSeen
	d.FolderDirs = s.FolderDirs
	d.NetworkShares = s.NetworkShares
	d.ResolverExplained = s.ResolverExplained
	return d
}
