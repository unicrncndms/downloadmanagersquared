package download

import (
	"errors"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	"downloadmanagersquared/engine/internal/paths"
)

// HTTP downloads have no swarm activity, file choices or info hash.
func (d *Download) Active() bool         { return false }
func (d *Download) Files() []FileSummary { return nil }
func (d *Download) InfoHash() string     { return "" }

// Resume lets a stopped download run again: back in the queue.
func (d *Download) Resume() { d.Stop(StatusQueued) }

// Discard stops the download for good. With deleteFile, an unfinished file
// goes, and a Download as folder's folder with it; a completed one is the user's.
func (d *Download) Discard(deleteFile bool) {
	finished := d.Status() == StatusCompleted
	d.Stop(StatusPaused)
	d.mvmu.Lock()
	defer d.mvmu.Unlock()
	d.dropParked()
	d.mu.Lock()
	set, inSet := d.set, d.inSetLocked()
	d.mu.Unlock()
	// A fetched part of a split archive still has its .part, for its Set.
	if !deleteFile || finished && !inSet {
		return
	}
	d.mu.Lock()
	var part, out, moveOut string
	var written []string
	var proof map[string]FileSig
	movePart := d.st.MovePart
	if d.st.Allocated {
		part = d.partPath()
		// Gone from its old path and at the planned one: the rename that was cut short went through. Else the plan owns nothing.
		if rp := d.st.RenamePart; rp != "" && !exists(part) && exists(rp) {
			part = rp
		}
	}
	if f := d.st.Folder; f != nil {
		if f.Made { // a folder the engine did not make may be the user's own
			out, moveOut = f.Out, f.MoveOut
			written, proof = slices.Clone(f.Written), maps.Clone(f.Proof)
			if f.RenameOut != "" && !exists(out) && exists(f.RenameOut) {
				out = f.RenameOut
			}
		}
	}
	d.mu.Unlock()
	if part != "" {
		if set != nil {
			set.discard(part)
		} else {
			os.Remove(part)
		}
	}
	if movePart != "" {
		os.Remove(movePart)
	}
	if finished {
		return // what is extracted stays, as a finished download's file does
	}
	if out != "" {
		removeOutputs(out, true, written, proof, os.Remove)
	}
	if moveOut != "" {
		// The engine's own half-copy of the folder: not when its path now leads into the folder it was copied from.
		if holdsSource(moveOut, out) {
			log.Printf("the folder an earlier move copied to is the download's own folder: not cleared")
		} else {
			os.RemoveAll(moveOut)
		}
	}
}

// DeleteFiles removes a finished download's file with del (the Recycle Bin),
// or for a Download as folder only the files it extracted and the folders
// that are left empty: its folder can hold the user's own files.
func (d *Download) DeleteFiles(del func(string) error) error {
	d.mu.Lock()
	var out string
	var made bool
	var written []string
	var proof map[string]FileSig
	if f := d.st.Folder; f != nil && f.On && f.Out != "" {
		out, made, written, proof = f.Out, f.Made, slices.Clone(f.Written), maps.Clone(f.Proof)
	}
	d.mu.Unlock()
	if out == "" {
		return del(d.Path())
	}
	return removeOutputs(out, made, written, proof, del)
}

// removeOutputs deletes with del the files an extraction wrote into out and the
// folders that are then empty (out itself only when the engine made it).
// Whatever else is in out stays, a half-extracted temporary file too, and a
// written file that no longer matches its proof (size, modification time).
func removeOutputs(out string, made bool, written []string, proof map[string]FileSig, del func(string) error) error {
	var first error
	var dirs []string
	for _, name := range written {
		rel := filepath.FromSlash(name)
		if !filepath.IsLocal(rel) {
			continue
		}
		p := filepath.Join(out, rel)
		fi, err := os.Lstat(p)
		switch {
		case err != nil:
		case fi.IsDir():
			dirs = append(dirs, p)
		case !fi.Mode().IsRegular() || !proofMatches(proof, name, fi):
			// Not what the engine finished (changed, replaced, or a state without proof): not ours to delete.
		default:
			if err := del(p); err != nil && !errors.Is(err, os.ErrNotExist) && first == nil {
				first = err
			}
		}
		for d := filepath.Dir(p); len(d) > len(out); d = filepath.Dir(d) {
			dirs = append(dirs, d)
		}
	}
	slices.SortFunc(dirs, func(a, b string) int { return len(b) - len(a) }) // inner folders first
	for _, d := range dirs {
		os.Remove(d) // fails while anything is in it
	}
	if made {
		os.Remove(out)
	}
	return first
}

// Yields is false: HTTP downloads go first in the queue.
func (d *Download) Yields() bool { return false }

// Rejoins is false: an HTTP download only runs in a slot.
func (d *Download) Rejoins() bool { return false }

// Retrying says the download is running but none of its links can fetch: each
// waits to retry or for the user. It holds no slot then, so the queue starts
// the next one. It says so until a link is ready again, also while a retry
// probes, so a probe that fails again doesn't take the slot back for a moment.
// Only the links decide it, never the speed: a slow download keeps its slot.
func (d *Download) Retrying() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.running {
		d.retrying = false
		return false
	}
	waiting, pending := 0, false
	for _, l := range d.st.Links {
		switch l.Status {
		case LinkReady:
			d.retrying = false
			return false
		case LinkRetrying, LinkFailed, LinkNeedsPage:
			waiting++
		case LinkPending, LinkProbing, LinkResolving: // under way: it keeps what it said
			pending = true
		}
	}
	if waiting > 0 && !pending {
		d.retrying = true
	}
	return d.retrying
}

// Added is when the download was added.
func (d *Download) Added() time.Time { return d.st.Added } // fixed when added: no lock needed

// Saved is the download's kind and the state that resumes it after a restart.
// The file is flushed to disk first, so the progress the state records is there
// even after a power cut.
func (d *Download) Saved() (string, any) {
	st := d.State()
	d.mu.Lock()
	f := d.file
	d.mu.Unlock()
	if f != nil {
		f.Sync() // FlushFileBuffers; fails harmlessly if the download closed it meanwhile
	}
	if st.Private {
		return "", st // no state file: the queue saves nothing for it
	}
	return "downloads", st
}

// VPN is the download's VPN mode.
func (d *Download) VPN() paths.Mode {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.st.VPN
}

// SetVPN changes which paths the download may use. A running download moves
// within a tick: connections on paths the mode no longer allows close, and
// paths it now allows are probed. Under VPN only with no tunnel up, the queue
// pauses it until one is.
func (d *Download) SetVPN(m paths.Mode) error {
	d.mu.Lock()
	if d.st.Status == StatusCompleted {
		d.mu.Unlock()
		return errors.New("the download is complete")
	}
	same := d.st.VPN == m
	d.st.VPN = m
	running := d.running
	d.mu.Unlock()
	if same {
		return nil
	}
	if running {
		d.dropUnusable(d.env.Paths(m))
	}
	d.changed()
	return nil
}

// dropUnusable stops at once every request on a path not in usable, as when
// the download was just switched to VPN only: waiting for the next tick would
// let them go on outside the tunnel a moment longer.
func (d *Download) dropUnusable(usable []Iface) {
	ok := make(map[string]bool, len(usable))
	for _, ifc := range usable {
		ok[ifc.ID] = true
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	for w := range d.workers {
		if !ok[w.iface] {
			w.cancel()
		}
	}
}

// PauseForVPN pauses a running or queued download because, under VPN only, no
// tunnel is up; the engine queues it again once one is. A paused, finished or
// failed download is left as it is.
func (d *Download) PauseForVPN() {
	d.mu.Lock()
	ok := d.running || d.st.Status == StatusQueued
	d.mu.Unlock()
	if !ok {
		return
	}
	d.Stop(StatusPaused)
	d.mu.Lock()
	d.st.Error, d.st.WaitVPN = "Waiting for the VPN: nothing is sent outside it. It resumes by itself once the VPN is connected.", true
	d.mu.Unlock()
	d.changed()
}

// WaitingForVPN is whether the download paused only because no tunnel was up.
func (d *Download) WaitingForVPN() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.st.Status == StatusPaused && d.st.WaitVPN
}

// ForgetTunnelLinks drops the links of extra tunnel paths that keep says are
// gone, as when the user lowers a line's tunnel count: their requests stop and
// they leave the card instead of showing failures under a bare ID. The first
// tunnel's link is never dropped (its path is the line's own).
func (d *Download) ForgetTunnelLinks(keep func(path string) bool) {
	d.mu.Lock()
	changed := false
	for id := range d.st.Links {
		if paths.TunnelSlotOf(id) <= 1 || keep(id) {
			continue
		}
		for w := range d.workers {
			if w.iface == id {
				w.cancel()
			}
		}
		if flight := d.probing[id]; flight != nil {
			flight.cancel()
			delete(d.probing, id)
		}
		delete(d.resolveAgain, id)
		delete(d.st.Links, id)
		changed = true
	}
	d.mu.Unlock()
	if changed {
		d.changed()
	}
}

// proofMatches: name has a proof and fi still matches it (no proof is no match, not a zero signature).
func proofMatches(proof map[string]FileSig, name string, fi os.FileInfo) bool {
	g, ok := proof[name]
	return ok && g.matches(fi)
}
