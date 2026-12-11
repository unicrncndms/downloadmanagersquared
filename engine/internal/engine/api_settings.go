package engine

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"downloadmanagersquared/engine/internal/logprivacy"
	"downloadmanagersquared/engine/internal/paths"
)

// setSettings changes the settings the patch names and applies what follows
// from them.
func (e *Engine) setSettings(p settingsPatch) (Settings, error) {
	e.settingsMu.Lock() // propagation and the VPN modes follow commit order
	defer e.settingsMu.Unlock()
	s, err := e.commitSettings(p.merge)
	if err != nil {
		return Settings{}, err
	}
	if p.has("IPv6") {
		e.refreshInterfaces() // IPv6-only interfaces come or go, the others get new bindings
	}
	// The VPN modes apply to every download of that type, not only new ones.
	if p.has("VPNHTTP") {
		e.setVPNAll(false, s.VPNHTTP)
	}
	if p.has("VPNTorrent") {
		e.setVPNAll(true, s.VPNTorrent)
	}
	return s, nil
}

// restoreSettings puts the settings page's choices back to the defaults.
func (e *Engine) restoreSettings() (Settings, error) {
	return e.applySettings(func(s *Settings) { *s = s.restored() })
}

// KeepAwake is the keepAwake setting, for the tray.
func (e *Engine) KeepAwake() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.settings.KeepAwake
}

// SpeedUnit is the speedUnit setting, for the tray.
func (e *Engine) SpeedUnit() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.settings.SpeedUnit
}

// What setInterface keeps: a Windows adapter id is a GUID and a PC has a few dozen
// adapters and tunnels at most; the map is saved and sent to every client on each change.
const (
	maxIfaceID = 200
	maxIfaces  = 256
)

// setInterface changes the settings of one interface.
func (e *Engine) setInterface(p ifacePatch) (Settings, error) {
	if p.ID == "" || len(p.ID) > maxIfaceID {
		return Settings{}, errors.New("not a connection id")
	}
	// The count is read under the lock the commit holds, so two new ids cannot both find room.
	e.settingsMu.Lock()
	defer e.settingsMu.Unlock()
	e.mu.Lock()
	_, known := e.settings.Interfaces[p.ID]
	full := len(e.settings.Interfaces) >= maxIfaces
	e.mu.Unlock()
	if !known && full {
		return Settings{}, errors.New("too many connections are saved")
	}
	return e.commitSettings(func(s *Settings) {
		is := s.Interfaces[p.ID]
		if is == nil {
			is = &IfaceSettings{}
			s.Interfaces[p.ID] = is
		}
		if p.Enabled != nil {
			v := *p.Enabled
			is.Enabled = &v
		}
		if p.Connections != nil {
			is.Connections = *p.Connections
		}
		if p.Upload != nil {
			v := *p.Upload
			is.Upload = &v
		}
		if p.UploadLimit != nil {
			is.UploadLimit = *p.UploadLimit
		}
		if p.DownloadLimit != nil {
			is.DownloadLimit = *p.DownloadLimit
		}
		if p.Label != nil {
			is.Label = cleanLabel(*p.Label)
		}
		if p.PIATunnels != nil {
			is.PIATunnels = *p.PIATunnels
		}
		if p.PIARegion != nil {
			is.PIARegion = *p.PIARegion
		}
		if p.Color != nil && *p.Color >= 0 && *p.Color < colorCount {
			v := *p.Color
			is.Color = &v
		}
		if p.TunnelColor != nil && *p.TunnelColor >= 0 && *p.TunnelColor < colorCount {
			v := *p.TunnelColor
			is.TunnelColor = &v
		}
		if p.Hidden != nil {
			is.Hidden = *p.Hidden
		}
	})
}

type ifacePatch struct {
	ID            string  `json:"id"`
	Enabled       *bool   `json:"enabled"`
	Connections   *int    `json:"connections"`
	Upload        *bool   `json:"upload"`
	UploadLimit   *int64  `json:"uploadLimit"`
	DownloadLimit *int64  `json:"downloadLimit"`
	Color         *int    `json:"color"`       // 0..5; anything else is ignored
	Label         *string `json:"label"`       // "" gives the Windows name back
	PIATunnels    *int    `json:"piaTunnels"`  // normalized before saving
	PIARegion     *string `json:"piaRegion"`   // "" follows PIA's own region, "auto" takes one no other tunnel uses
	TunnelColor   *int    `json:"tunnelColor"` // its tunnel's colour, 0..5
	Hidden        *bool   `json:"hidden"`      // folded away and never used
}

// cleanLabel is a name the user typed: trimmed, at most 40 characters.
func cleanLabel(s string) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) > 40 {
		r = r[:40]
	}
	return string(r)
}

// forgetInterface drops what is saved about an interface that is not connected:
// its settings, its tunnel and its place in the list.
func (e *Engine) forgetInterface(id string) error {
	e.settingsMu.Lock()
	defer e.settingsMu.Unlock()
	errInUse := errors.New("that connection is in use now")
	e.mu.Lock()
	ent := e.ifaces[id]
	if ent != nil && ent.present {
		e.mu.Unlock()
		return errInUse
	}
	e.mu.Unlock()
	// The interface may come back while the file is written: checked again under e.mu
	// before the install, and only then is its tunnel removed, so a refusal keeps both.
	s, err := e.saveCommitIf(func(s *Settings) {
		delete(s.Interfaces, id)
		if s.MainInterface == id {
			s.MainInterface = ""
		}
	}, func() error {
		if ent := e.ifaces[id]; ent != nil && ent.present {
			return errInUse
		}
		if err := e.vpn.Remove(id); err != nil {
			return fmt.Errorf("removing the tunnel: %w", err)
		}
		return nil
	}, func() {
		if ent := e.ifaces[id]; ent != nil {
			ent.socks.Close()
			if ent.binding != nil {
				ent.binding.Close()
			}
			delete(e.ifaces, id)
		}
	})
	if err != nil {
		return err
	}
	e.settingsChanged(s)
	return nil
}

// applySettings commits a change and propagates it, one save at a time:
// settingsMu is taken before e.mu and never inside anything that holds e.mu.
func (e *Engine) applySettings(f func(*Settings)) (Settings, error) {
	e.settingsMu.Lock()
	defer e.settingsMu.Unlock()
	return e.commitSettings(f)
}

// commitSettings is applySettings for a caller holding settingsMu.
func (e *Engine) commitSettings(f func(*Settings)) (Settings, error) {
	s, err := e.saveCommit(f)
	if err != nil {
		return Settings{}, err
	}
	e.settingsChanged(s)
	return s, nil
}

// saveCommit applies f to the settings and saves them, the file written
// outside e.mu: every client, the tick and each new connection need e.mu, and
// the write can take seconds on a busy disk. It returns only once the file is
// written. The caller holds settingsMu, so no other commit runs meanwhile; a
// change made in memory meanwhile (settingsTouchedLocked) is kept by building
// again from it. f nil saves the settings as they are.
func (e *Engine) saveCommit(f func(*Settings)) (Settings, error) {
	return e.saveCommitIf(f, nil, nil)
}

// saveCommitIf is saveCommit with a check, under e.mu before the install
// (the change is dropped if it fails), and a step done under e.mu with it.
func (e *Engine) saveCommitIf(f func(*Settings), check func() error, then func()) (Settings, error) {
	if e.settingsShut {
		return Settings{}, errors.New("the engine is stopping")
	}
	for wrote := false; ; wrote = true {
		e.mu.Lock()
		gen, next := e.settingsGen, e.settings.clone()
		e.mu.Unlock()
		if f != nil {
			f(&next)
			next.normalize()
		}
		if err := e.saveSettings(next); err != nil {
			if wrote {
				e.settingsDirty.Store(true) // the file holds an earlier try memory never took: the tick writes memory back
			}
			return Settings{}, err
		}
		e.mu.Lock()
		if e.settingsGen != gen {
			e.mu.Unlock()
			continue
		}
		if check != nil {
			if err := check(); err != nil {
				e.mu.Unlock()
				e.settingsDirty.Store(true) // the file has the change memory doesn't: the tick writes memory back
				return Settings{}, err
			}
		}
		if f != nil {
			e.installSettingsLocked(next)
		}
		if then != nil {
			then()
		}
		e.settingsDirty.Store(false)
		e.settingsFails = 0
		s := e.settings.clone()
		e.mu.Unlock()
		return s, nil
	}
}

func (e *Engine) installSettingsLocked(next Settings) {
	e.settings = next
	logprivacy.Set(logprivacy.Parse(e.settings.LogPrivacy)) // the log writer can't take e.mu: it may run under it
	e.keepingNow()
	e.applyLimitsLocked()
}

func (e *Engine) settingsChanged(s Settings) {
	if e.afterCommit != nil {
		e.afterCommit() // test seam: a save held between commit and propagation
	}
	e.forgetRemovedTunnels(s)
	e.tickVPN(time.Now()) // a tunnel follows its interface being switched off or on
	e.syncTorrentIfaces() // enabled interfaces, upload or the main one may have changed
	e.broadcast("settings", s)
}

// forgetRemovedTunnels takes the links of extra tunnels the settings no longer
// have (a lowered piaTunnels) off every download.
func (e *Engine) forgetRemovedTunnels(s Settings) {
	keep := func(path string) bool {
		iface, _ := paths.IfaceOf(path)
		n := 1
		if is := s.Interfaces[iface]; is != nil && is.PIATunnels > 1 {
			n = is.PIATunnels
		}
		return paths.TunnelSlotOf(path) <= n
	}
	for _, d := range e.queue.List() {
		if f, ok := d.(interface{ ForgetTunnelLinks(func(string) bool) }); ok {
			f.ForgetTunnelLinks(keep)
		}
	}
}

// maxRegionRules bounds an avoid or prefer list: PIA has about a hundred regions.
const maxRegionRules = 200

// cleanRegionList is a list of region IDs and country codes, trimmed and without
// repeats. An entry is a region ID (letters, digits, "_" and "-") or two letters.
func cleanRegionList(in []string) ([]string, error) {
	if len(in) > maxRegionRules {
		return nil, errors.New("too many regions in the list")
	}
	var out []string
	seen := map[string]bool{}
	for _, e := range in {
		e = strings.ToLower(strings.TrimSpace(e))
		if e == "" || seen[e] {
			continue
		}
		if len(e) > 40 || strings.Trim(e, "abcdefghijklmnopqrstuvwxyz0123456789_-") != "" {
			return nil, errors.New("not a PIA region: " + e)
		}
		seen[e] = true
		out = append(out, e)
	}
	return out, nil
}
