package download

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"path"
	"slices"
	"strings"
	"time"
	"unicode"

	"downloadmanagersquared/engine/internal/archive"
	"downloadmanagersquared/engine/internal/netif"
	"downloadmanagersquared/engine/internal/paths"
)

type probeResult struct {
	status  int
	size    int64 // -1 when unknown
	rangeOK bool
	isPage  bool // the server sent an HTML page, not the file
	name    string
	version Version
	wait    time.Duration // how long a busy server asked us to stay away
	dups    []string      // mirrors the server named (Link: rel=duplicate)
	family  string        // "IPv4" or "IPv6": what the answer came over
	plain   bool          // an https link the server redirected to plain http
	msg     string        // FTP: the server's refusal, shown in place of "HTTP <status>"
	fail    string        // the link can never work (an untrusted certificate, a folder): given up at once
	hostKey *HostKeyAsk   // SFTP: the server's key is unknown, waiting for the user's trust
}

// busy: the server pushed back. That says nothing about the link itself.
func (r probeResult) busy() bool { return serverBusy(r.status) }

// serverBusy: statuses that mean "come back later".
func serverBusy(status int) bool { return status == 429 || status == 503 }

// rejected means this link is no good for this IP (expired, IP-bound or a landing page).
func (r probeResult) rejected() bool { return !r.busy() && (linkRejected(r.status) || r.isPage) }

// linkRejected: statuses that mean the link itself is not valid for this IP.
func linkRejected(status int) bool {
	switch status {
	case 401, 403, 404, 410:
		return true
	}
	return false
}

// SanitizeFilename makes a name safe to create on Windows, by the same rules
// as a Download as folder's entries. "" stays "": the name is still unknown.
func SanitizeFilename(name string) string {
	name = strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' || unicode.IsControl(r) {
			return '_'
		}
		return r
	}, name)
	if name = strings.Trim(name, " ."); name == "" {
		return ""
	}
	name = archive.CleanPart(name)
	if len(name) > 200 {
		ext := path.Ext(name)
		if len(ext) > 20 {
			ext = ""
		}
		// Never half a character, and never a trailing dot or space, which Windows drops from the name.
		name = strings.TrimRight(strings.ToValidUTF8(name[:200-len(ext)], ""), " .") + ext
	}
	return name
}

type errKind int

const (
	kindNet     errKind = iota
	kindExpired         // link rejected: needs a new probe or resolve
	kindBusy            // 429/503: the server pushed back
	kindRange           // server does not honor ranges on this link
	kindChanged         // the file on the server is no longer the one being downloaded
	kindDisk
	kindHTTP // any other error status
)

type fetchError struct {
	kind       errKind
	msg        string
	retryAfter time.Duration
	err        error // kindDisk: the write error, for drivePause
	stalled    bool  // the server went quiet: not a reset, so it is no quick retry
}

func (e *fetchError) Error() string { return e.msg }

type probeFlight struct {
	gen    int
	cancel context.CancelFunc
}

func (d *Download) probe(ctx context.Context, ifc Iface, l Link, flight *probeFlight) {
	res, err := fetcherFor(d, ifc, l).probe(ctx)
	usable := map[string]Iface{}
	all := d.env.Paths(d.VPN())
	for _, u := range all {
		usable[u.ID] = u
	}
	mainID := mainOf(all)
	d.mu.Lock()
	if d.probing[ifc.ID] != flight {
		d.mu.Unlock()
		return // the extra path retired while this request was in flight
	}
	delete(d.probing, ifc.ID)
	cur := d.st.Links[ifc.ID]
	if cur == nil || cur.URL != l.URL || cur.Status != LinkProbing {
		d.mu.Unlock()
		return
	}
	active, present := usable[ifc.ID]
	if ctx.Err() != nil || (paths.TunnelSlotOf(ifc.ID) > 1 && (!present || active.Gen != flight.gen)) {
		cur.requeue()
		d.mu.Unlock()
		return
	}
	cur.probeGen = flight.gen
	if err == nil && ifc.ByFamily != nil {
		cur.Family = res.family // a new probe chooses again
	}
	if err == nil && res.plain {
		cur.PlainHTTP = true // kept: bytes already in the file may have come unencrypted
	}
	if err == nil && !res.rejected() && res.status < 400 && ifc.ID != mainID && d.mainMayAnswerLocked(usable, mainID) {
		cur.hold(time.Now(), res) // the main interface decides what the file is
	} else {
		d.applyProbeLocked(ifc.ID, cur, res, err)
	}
	d.mu.Unlock()
	d.changed()
	d.kick()
}

func (d *Download) applyProbeLocked(ifaceID string, l *Link, r probeResult, err error) {
	defer d.leaveMirrorLocked(ifaceID, l)
	mirror := d.mirrorLocked(l.URL) != nil
	if err != nil {
		log.Printf("download %s probe via %s: %v", d.st.ID, ifaceID, err)
		if errors.Is(err, netif.ErrInternalTarget) {
			l.fail(netif.ErrInternalTarget.Error()) // not a network that comes back
			return
		}
		l.probeFailed(time.Now(), shortErr(err))
		return
	}
	log.Printf("download %s probe via %s: HTTP %d, size %d, ranges %v, page %v", d.st.ID, ifaceID, r.status, r.size, r.rangeOK, r.isPage)
	if r.fail != "" {
		if r.hostKey != nil && (d.st.HostAsk == nil || paths.TunnelSlotOf(ifaceID) <= 1) {
			d.st.HostAsk = r.hostKey
		}
		l.fail(r.fail)
		return
	}
	if r.busy() {
		now := time.Now()
		d.ifRun(ifaceID).backoff.pushedBack(now, r.wait)
		l.serverBusy(now, r.wait, cmp.Or(r.msg, fmt.Sprintf("server busy: HTTP %d", r.status)))
		return
	}
	if r.rejected() {
		reason := withLogin(fmt.Sprintf("link not valid on this connection (HTTP %d)", r.status), r.status)
		if r.isPage {
			reason = "link leads to " + pageAnswer
		}
		switch {
		case mirror:
			l.fail(reason) // a mirror has no landing page: the next mirror is tried
		case d.st.PageURL == "" && l.Bytes > 0 && l.HTTPErrors+1 < maxHTTPErrors:
			// This interface fetched the file before, and no page is known to
			// resolve from: more likely a passing refusal (a VPN reconnect, a
			// rate-limit page) than a dead link. Only the last try asks for a page.
			l.httpError(time.Now(), reason)
		case r.isPage && d.st.PageURL == "" && l.URL == d.st.URL:
			// Either the link is a landing page, or it is the file link and this
			// interface got an error page for it. Decide once every interface has answered.
			l.webPage()
		default:
			d.needResolveLocked(ifaceID, l, reason)
		}
		return
	}
	if r.status >= 400 {
		l.httpError(time.Now(), cmp.Or(r.msg, fmt.Sprintf("HTTP %d", r.status)))
		return
	}
	if why := d.mirrorMismatchLocked(r); mirror && why != "" {
		l.mismatch(why)
		return
	}
	if !d.st.Probed {
		d.st.Size, d.st.RangeOK, d.st.RemoteName, d.st.Probed = r.size, r.rangeOK && r.size > 0, r.name, true
		d.st.Version = r.version
		if d.st.Filename == "" {
			d.st.Filename = r.name
		}
		if d.st.Filename == "" {
			d.st.Filename = "download"
		}
		d.folderProbedLocked()
		if len(d.st.Mirrors) == 0 && len(r.dups) > 0 && r.version.hashed() && !d.folderOnLocked() {
			// Only with the server's checksum: it is what tells the mirrors' copies apart.
			d.addMirrorsLocked(ifaceID, r.dups)
		}
	} else {
		if r.size != d.st.Size {
			l.mismatch(fmt.Sprintf("different file size (%d vs %d bytes)", r.size, d.st.Size))
			return
		}
		if !mirror && d.st.RemoteName != "" && r.name != "" && !strings.EqualFold(r.name, d.st.RemoteName) {
			l.mismatch(fmt.Sprintf("different file name (%q vs %q)", r.name, d.st.RemoteName))
			return
		}
		if d.st.RangeOK && !r.rangeOK {
			l.fail("this link does not allow split downloading")
			return
		}
		if d.st.RangeOK && (!mirror || d.st.SingleMirror) && !r.version.same(d.st.Version) {
			l.mismatch(versionMsg) // its bytes don't belong with the ones on disk
			return
		}
	}
	l.Version = r.version
	l.ready()
}

// decidePageHitsLocked settles interfaces that got a web page for the source URL.
// If another interface got the file, the link is the file and those interfaces
// need their own link from the landing page. Only if no interface got the file is
// the link itself the landing page.
func (d *Download) decidePageHitsLocked(usable map[string]Iface, mainID string) {
	var hits []string
	for id, l := range d.st.Links {
		if l.pageHit {
			hits = append(hits, id)
		}
	}
	if len(hits) == 0 {
		return
	}
	for id := range d.probing {
		if !optionalProbePath(id, mainID) {
			return
		}
	}
	if !d.st.Probed && d.st.PageURL == "" {
		mainHit := d.st.Links[mainID] != nil && d.st.Links[mainID].pageHit
		var unprobed []string
		for id := range usable {
			l := d.st.Links[id]
			if optionalProbePath(id, mainID) {
				if l != nil && l.Status == LinkPending {
					unprobed = append(unprobed, id)
				}
				continue
			}
			if mainHit && id != mainID && l != nil && l.Status == LinkPending {
				// shortcut: a pending link counts as never probed; a retrying one woken meanwhile is misjudged, fixed by its own resolve
				unprobed = append(unprobed, id)
				continue
			}
			if l == nil || l.answering() {
				return // still waiting on an interface that might get the file
			}
		}
		d.st.PageURL = d.st.URL
		hits = append(hits, unprobed...) // the main interface got the page: they need their own link, not a probe of it
	}
	for _, id := range hits {
		l := d.st.Links[id]
		d.needResolveLocked(id, l, "this connection gets "+pageAnswer)
	}
}

// mainMayAnswerLocked: the main interface's probe is still to come, so answers
// from the other interfaces wait for it.
func (d *Download) mainMayAnswerLocked(usable map[string]Iface, mainID string) bool {
	if d.st.Probed {
		return false
	}
	if _, ok := usable[mainID]; !ok {
		return false
	}
	l := d.st.Links[mainID]
	return l == nil || l.answering()
}

// settleHeldLocked applies held answers once the main interface has decided the
// file, or can't. In the second case the earliest answer decides it.
func (d *Download) settleHeldLocked(usable map[string]Iface, mainID string) {
	if d.mainMayAnswerLocked(usable, mainID) {
		return
	}
	var ids []string
	for id, l := range d.st.Links {
		if l.held != nil {
			ids = append(ids, id)
		}
	}
	slices.SortFunc(ids, func(a, b string) int {
		aOptional, bOptional := optionalProbePath(a, mainID), optionalProbePath(b, mainID)
		if aOptional != bOptional {
			if aOptional {
				return 1
			}
			return -1
		}
		return d.st.Links[a].heldAt.Compare(d.st.Links[b].heldAt)
	})
	for _, id := range ids {
		l := d.st.Links[id]
		d.applyProbeLocked(id, l, *l.takeHeld(), nil)
	}
}

// optionalProbePath is an extra that cannot delay the main path's decision.
func optionalProbePath(id, mainID string) bool {
	return id != mainID && paths.TunnelSlotOf(id) > 1
}

// retireExtraProbesLocked drops answers and cancels requests from an extra
// stack that disappeared, leaving its saved link and downloaded ranges intact.
func (d *Download) retireExtraProbesLocked(usable map[string]Iface) bool {
	changed := false
	for id, l := range d.st.Links {
		if l.Status != LinkProbing || paths.TunnelSlotOf(id) <= 1 {
			continue
		}
		gen := l.probeGen
		flight := d.probing[id]
		if flight != nil {
			gen = flight.gen
		}
		if ifc, ok := usable[id]; ok && ifc.Gen == gen {
			continue
		}
		if flight != nil {
			flight.cancel()
			delete(d.probing, id)
		}
		l.requeue()
		changed = true
	}
	return changed
}

func (d *Download) needResolveLocked(ifaceID string, l *Link, reason string) {
	if l.needResolve(d.st.PageURL != "", reason) {
		d.requestResolveLocked(ifaceID)
	}
}

func (d *Download) requestResolveLocked(ifaceID string) {
	id, page, browser := d.st.ID, d.st.PageURL, d.st.Browser
	go d.env.RequestResolve(id, ifaceID, page, browser)
}
