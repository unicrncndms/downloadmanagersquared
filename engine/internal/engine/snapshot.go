package engine

import (
	"net"
	"sort"
	"time"

	"downloadmanagersquared/engine/internal/download"
	"downloadmanagersquared/engine/internal/netif"
	"downloadmanagersquared/engine/internal/paths"
	"downloadmanagersquared/engine/internal/rate"
	"downloadmanagersquared/engine/internal/vpn"
)

type IfaceView struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	WindowsName string   `json:"windowsName"` // the name Windows gives it; Name is the user's when set
	Description string   `json:"description"`
	IP          string   `json:"ip"` // IPv4, else IPv6
	IP6         string   `json:"ip6,omitempty"`
	Families    []string `json:"families,omitempty"` // "IPv4", "IPv6": the badge
	Present     bool     `json:"present"`
	Color       int      `json:"color"` // palette index the pages show it (and its tunnel) in
	Enabled     bool     `json:"enabled"`
	VPN         bool     `json:"vpn"`
	IsDefault   bool     `json:"isDefault"`
	IsMain      bool     `json:"isMain"`
	Connections int      `json:"connections"`
	SocksPort   int      `json:"socksPort"`
	Speed       float64  `json:"speed"`
	AvgSpeed    float64  `json:"avgSpeed,omitempty"` // bytes per second it manages alone, averaged over time nothing held it back; 0 until known

	Upload        bool   `json:"upload"`
	UploadLimit   int64  `json:"uploadLimit"`         // bytes per second, 0 = none
	DownloadLimit int64  `json:"downloadLimit"`       // bytes per second, 0 = none
	Incoming      string `json:"incoming"`            // torrent peers can connect in: "reachable", "forwarded" (a port the user typed in, unchecked), "outgoing" (only), "" (not known yet)
	PIARegion     string `json:"piaRegion,omitempty"` // its PIA tunnel's region; "": PIA's own setting
	Region        string `json:"region,omitempty"`    // a PIA tunnel: the name of the region it is in
	Hidden        bool   `json:"hidden,omitempty"`    // folded away on the pages, never used

	// Tunnels are paths of their own, listed after the interfaces.
	Tunnel        bool   `json:"tunnel,omitempty"`
	TunnelSlot    int    `json:"tunnelSlot,omitempty"`   // numbered PIA tunnels
	TunnelServer  string `json:"tunnelServer,omitempty"` // numbered PIA tunnels
	Of            string `json:"of,omitempty"`           // a tunnel's interface
	TunnelState   string `json:"tunnelState,omitempty"`  // "up", "connecting", "down" (retrying), "off" (its interface isn't used)
	TunnelError   string `json:"tunnelError,omitempty"`
	TunnelNote    string `json:"tunnelNote,omitempty"`    // the config points at this computer or the LAN, in words: a warning, the tunnel runs
	HasTunnel     bool   `json:"hasTunnel,omitempty"`     // an interface with a tunnel configured
	Provider      string `json:"provider,omitempty"`      // a tunnel's: "conf" or "pia"
	ForwardedPort int    `json:"forwardedPort,omitempty"` // an imported tunnel's port typed in by the user
	// The other enabled interfaces behind the same router (same gateway MAC),
	// by name: together they are no faster than one. Only a warning.
	SameRouter []string `json:"sameRouter,omitempty"`
}

type StateEvent struct {
	Downloads  []download.Summary      `json:"downloads"`
	Groups     []download.GroupSummary `json:"groups"` // each Group of two or more downloads
	Interfaces []IfaceView             `json:"interfaces"`
	PIA        vpn.PIAView             `json:"pia"`
	Speed      float64                 `json:"speed"`
	ETA        float64                 `json:"eta"`
	Active     int                     `json:"active"`
	Update     *UpdateView             `json:"update,omitempty"`       // a newer release exists
	IPv6Only   []string                `json:"ipv6Only,omitempty"`     // adapters left out because they have only IPv6 and IPv6 is off
	VPNDown    bool                    `json:"vpnDown,omitempty"`      // downloads under VPN only stopped because the VPN dropped (noticeVPN)
	DropsWiFi  bool                    `json:"dropsWifi,omitempty"`    // Windows drops Wi-Fi while another line is up (dropsWiFi)
	Asks       []AskView               `json:"asks,omitempty"`         // downloads held back until the user answers (asks.go)
	AddExt     bool                    `json:"addExtension,omitempty"` // no browser's extension is connected and the user hasn't opted out: the window offers it
}

// BadgeEvent is all the toolbar badge needs of the state: how many downloads
// run and which need the user or failed (extension/lib/list.js badgeOf).
type BadgeEvent struct {
	Running int      `json:"running"`
	Needs   []string `json:"needs"`
}

func badgeOf(sums []download.Summary) BadgeEvent {
	b := BadgeEvent{Needs: []string{}}
	for _, s := range sums {
		if s.Status == download.StatusRunning {
			b.Running++
		}
		if s.Section == "needs" || s.Status == download.StatusFailed {
			b.Needs = append(b.Needs, s.ID)
		}
	}
	return b
}

func (e *Engine) updateSnapshot(dt time.Duration) {
	sums := []download.Summary{}
	browsers := []string{} // each download's browser, for Record recipe
	for _, d := range e.queue.List() {
		sums = append(sums, d.Summary())
		browsers = append(browsers, d.Browser())
	}
	speeds := map[string]float64{}
	var total float64
	var remaining int64
	active := 0
	for _, s := range sums {
		for id, l := range s.Links {
			speeds[id] += l.Speed
		}
		if s.Status == download.StatusRunning {
			total += s.Speed
			active++
		}
		// Time left is for all that will download, not only what runs now:
		// a split archive's parts queued behind the one running count too.
		if (s.Status == download.StatusRunning || s.Status == download.StatusQueued) && s.Size > 0 {
			remaining += s.Size - s.Done
		}
	}

	update := e.updates.view()
	e.mu.Lock()
	defer e.mu.Unlock()
	resolving := e.resolvingIDsLocked()
	noResolver := len(resolving) > 0 && e.own == nil && e.onlyNonResolvingLocked() // without a Chromium to drive
	for i := range sums {
		if noResolver && resolving[sums[i].ID] {
			for id, l := range sums[i].Links {
				if l.Status == download.LinkResolving {
					l.Label = "Needs Firefox or a Firefox-based browser open"
					sums[i].Links[id] = l
				}
			}
		}
		sums[i].Actions.RecordRecipe = e.canRecordLocked(sums[i], browsers[i], resolving)
		e.markLimitLocked(&sums[i], total, speeds)
	}
	now := time.Now()
	e.cum += total * dt.Seconds()
	e.meter.Window = time.Duration(e.settings.ETAWindowSec) * time.Second
	e.meter.Add(now, int64(e.cum))
	if active == 0 {
		e.meter.Reset()
		e.eta.Clear()
	} else {
		e.eta.Update(now, remaining, e.meter.Rate())
	}

	mainID := paths.MainInterface(e.pathSnapshotLocked())
	tunnels := e.vpn.Status(now)
	hasTunnel := map[string]bool{}
	for _, st := range tunnels {
		hasTunnel[st.Iface] = true
	}
	var used []netif.Interface
	for _, ent := range e.ifaces {
		if ent.present && e.enabledLocked(ent) {
			used = append(used, ent.info)
		}
	}
	sameRouter := netif.SameRouter(used)
	e.learnSpeedsLocked(sums, speeds, sameRouter, dt)
	views := []IfaceView{}
	for id, ent := range e.ifaces {
		var same []string
		for _, other := range sameRouter[id] {
			same = append(same, e.nameLocked(other, e.ifaces[other].info.Name))
		}
		sort.Strings(same)
		up, down := ent.shaper.Limits()
		var region string
		var hidden bool
		if s := e.settings.Interfaces[id]; s != nil {
			region, hidden = s.PIARegion, s.Hidden
		}
		views = append(views, IfaceView{
			ID: id, Name: e.nameLocked(id, ent.info.Name), WindowsName: ent.info.Name, Description: ent.info.Description, IP: ipText(ent.info.IP()), IP6: ipText(ent.info.IPv6),
			Families: ent.info.Families(),
			Present:  ent.present, Color: e.colorLocked(id), Enabled: e.enabledLocked(ent), VPN: ent.info.VPN,
			IsDefault: ent.info.IsDefault, IsMain: id == mainID, Connections: e.connsLocked(id),
			SocksPort: ent.socks.Port(), Speed: speeds[id], AvgSpeed: e.bases.avg(id),
			Upload: e.uploadLocked(id), UploadLimit: up, DownloadLimit: down,
			Incoming: incomingText(ent.incoming), HasTunnel: hasTunnel[id], SameRouter: same, PIARegion: region, Hidden: hidden,
		})
	}
	sort.Slice(views, func(i, j int) bool {
		if views[i].Present != views[j].Present {
			return views[i].Present
		}
		return views[i].Name < views[j].Name
	})
	tviews := e.tunnelViewsLocked(tunnels, speeds)
	sort.Slice(tviews, func(i, j int) bool { return tviews[i].Name < tviews[j].Name })
	views = append(views, tviews...)
	e.snapshot = StateEvent{Downloads: sums, Groups: download.Groups(sums), Interfaces: views, PIA: e.vpn.PIA(), Speed: total, ETA: e.eta.Seconds(), Active: active, Update: update, IPv6Only: e.ipv6Only, DropsWiFi: e.dropsWiFi, VPNDown: e.vpnDown, Asks: e.asksLocked(), AddExt: !e.settings.NoExtension && e.settings.ExtensionSeen != Version && !e.extensionConnectedLocked()}
}

// markLimitLocked names the limit holding the running download s back: its own,
// then a connection's it fetches over, then the one for all connections.
func (e *Engine) markLimitLocked(s *download.Summary, total float64, speeds map[string]float64) {
	if s.Status != download.StatusRunning {
		return
	}
	caps := []rate.Cap{{Name: "this download's limit", Limit: s.Limit, Speed: s.Speed}}
	for id, l := range s.Links {
		if ent := e.ifaces[id]; ent != nil && l.Speed > 0 {
			_, down := ent.shaper.Limits()
			caps = append(caps, rate.Cap{Name: e.nameLocked(id, ent.info.Name) + "'s limit", Limit: down, Speed: speeds[id]})
		}
	}
	caps = append(caps, rate.Cap{Name: "the limit for all connections", Limit: e.settings.DownloadLimit, Speed: total})
	if c, ok := rate.Binding(caps...); ok {
		s.LimitedBy, s.LimitedTo = c.Name, c.Limit
	}
}

func ipText(ip net.IP) string {
	if ip == nil {
		return ""
	}
	return ip.String()
}

func incomingText(in incoming) string {
	switch {
	case in.checked.IsZero():
		return ""
	case in.reachable:
		return "reachable"
	}
	return "outgoing"
}

func (e *Engine) Snapshot() StateEvent {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.snapshot
}
