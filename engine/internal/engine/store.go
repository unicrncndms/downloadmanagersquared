package engine

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"downloadmanagersquared/engine/internal/atomicfile"
	"downloadmanagersquared/engine/internal/download"
	"downloadmanagersquared/engine/internal/paths"
	"downloadmanagersquared/engine/internal/queue"
	"downloadmanagersquared/engine/internal/torrent"
)

// loadDownloads restores both kinds, in the order they were added. Unreadable
// state files are set aside, with one balloon for all of them.
func (e *Engine) loadDownloads() {
	id := setAsideCrashed(e.dir)
	// Only a crash: a power cut or a Windows shutdown in the window is no state's fault.
	if rid := setAsideResumed(e.dir, e.unclean && crashedLastRun(e.dir)); id == "" {
		id = rid
	}
	if id != "" {
		notify("A download was set aside", "The engine stopped while restoring it. Its state is kept as "+id+".json.broken; the rest are restored.", nil)
	}
	var all []queue.Entry
	states, broken := readStates[download.State](filepath.Join(e.dir, "downloads"))
	for _, st := range states {
		markLoading(e.dir, "downloads", st.ID)
		if st.Status == download.StatusRunning || st.Status == download.StatusVerifying {
			st.Status = download.StatusQueued
		}
		st.VPN = paths.ParseMode(string(st.VPN), paths.Off) // saved before modes were spelled out
		all = append(all, download.New(e, st))
	}
	tstates, tbroken := readStates[torrent.State](filepath.Join(e.dir, "torrents"))
	if n := broken + tbroken; n == 1 {
		notify("A download couldn't be restored", "Its unfinished file ends in .dms.part and can be deleted.", nil)
	} else if n > 1 {
		notify("Downloads couldn't be restored", fmt.Sprintf("%d downloads couldn't be restored. Their unfinished files end in .dms.part and can be deleted.", n), nil)
	}
	for _, st := range tstates {
		// Seeding and fetching metadata go on (schedule restarts them); the rest queue again.
		switch st.Status {
		case download.StatusRunning, torrent.StatusChecking:
			st.Status = download.StatusQueued
		}
		st.VPN = paths.ParseMode(string(st.VPN), paths.Off)
		markLoading(e.dir, "torrents", st.ID)
		t, err := e.session(st.VPN).Add(st)
		if err != nil {
			log.Printf("skipping torrent %s: %v", st.ID, err)
			continue
		}
		all = append(all, t)
	}
	os.Remove(filepath.Join(e.dir, loadingFile)) // all loaded: a later crash is not a state's fault
	e.queue = queue.New(e.dir, all)
	for _, st := range tstates {
		if st.HasPlainMagnet() {
			e.queue.MarkDirty(st.ID)
		}
	}
	for _, st := range states {
		if st.HasPlainCookies() || st.Folder != nil && st.Folder.ArchiveDiscardReady {
			// Rewrite legacy cookies and settle any restored archive completion checkpoint.
			e.queue.MarkDirty(st.ID)
		}
	}
}

// loadingFile names the saved state being loaded ("downloads/<id>"). One left at
// start means that state stopped the engine while loading.
const loadingFile = "loading"

func markLoading(dir, kind, id string) {
	os.WriteFile(filepath.Join(dir, loadingFile), []byte(kind+"/"+id), 0o600)
}

// setAsideCrashed moves the state named by a leftover loading file to
// <id>.json.broken, so it can't crash every start. It returns that id, or "".
func setAsideCrashed(dir string) string {
	b, err := os.ReadFile(filepath.Join(dir, loadingFile))
	if err != nil {
		return ""
	}
	os.Remove(filepath.Join(dir, loadingFile))
	return setAsideNamed(dir, string(b))
}

// setAsideNamed sets aside the state named "kind/id"; its id, or "" when the
// name is not a plain state of this folder.
func setAsideNamed(dir, name string) string {
	kind, id, _ := strings.Cut(name, "/")
	if kind != "downloads" && kind != "torrents" || !plainID.MatchString(id) {
		return ""
	}
	f := filepath.Join(dir, kind, id+".json")
	st, err := atomicfile.ReadCapped(f, maxStateFile)
	if err != nil {
		return ""
	}
	log.Printf("state %s was loading when the engine stopped: set aside", f)
	setAsideWithoutCookies(f, st)
	return id
}

// resumeWindow is how long after start a crash is blamed on the first entry
// that started running; resumingFile lists those entries, one "kind/id" a line.
const (
	resumeWindow = 30 * time.Second
	resumingFile = "resuming"
)

// noteResuming records, during the resume window, each entry that started
// running, in order; after the window it removes the record. Called by schedule.
func (e *Engine) noteResuming() {
	e.resumeMu.Lock()
	defer e.resumeMu.Unlock()
	if e.resuming == nil && e.openedAt.IsZero() {
		return // already past the window
	}
	path := filepath.Join(e.dir, resumingFile)
	if time.Since(e.openedAt) >= resumeWindow {
		os.Remove(path)
		e.openedAt, e.resuming = time.Time{}, nil
		return
	}
	n := len(e.resuming)
	for _, en := range e.queue.List() {
		kind := "downloads"
		if en.Yields() {
			kind = "torrents"
		}
		if key := kind + "/" + en.ID(); en.Running() && !slices.Contains(e.resuming, key) {
			e.resuming = append(e.resuming, key)
		}
	}
	if len(e.resuming) > n {
		os.WriteFile(path, []byte(strings.Join(e.resuming, "\n")), 0o600)
	}
}

// crashedLastRun: the last run left a crash trace. dms-engine writes a
// startedMark line to crash.log at each start (cmd/dms-engine/logfile.go) and the
// runtime writes a fatal error after it, so the section before this run's mark
// holds the last run's trace. A crash.log grown past its cap went to crash.log.old
// at this start, with the last run's section at its end.
func crashedLastRun(dir string) bool {
	b, _ := os.ReadFile(filepath.Join(dir, "crash.log"))
	parts := strings.Split(string(b), startedMark)
	if len(parts) == 2 { // only this run's mark
		b, _ = os.ReadFile(filepath.Join(dir, "crash.log.old"))
		parts = append(strings.Split(string(b), startedMark), "")
	}
	if len(parts) < 3 {
		return false
	}
	_, trace, _ := strings.Cut(parts[len(parts)-2], "\n") // past the mark's own time
	return strings.TrimSpace(trace) != ""
}

// startedMark begins each run's section of crash.log.
const startedMark = "=== engine started"

// setAsideResumed: after an unclean stop, the first entry that started in the
// last run's resume window is set aside as <id>.json.broken; its id, or "".
func setAsideResumed(dir string, unclean bool) string {
	path := filepath.Join(dir, resumingFile)
	b, err := os.ReadFile(path)
	os.Remove(path)
	if err != nil || !unclean {
		return ""
	}
	first, _, _ := strings.Cut(string(b), "\n")
	return setAsideNamed(dir, first)
}

// readStates reads every saved state in dir that has an ID. The others are
// set aside as <id>.json.broken; broken counts them.
func readStates[S interface{ download.State | torrent.State }](dir string) (out []S, broken int) {
	older, _ := filepath.Glob(filepath.Join(dir, "*.json.broken"))
	for _, f := range older { // set aside by a version that kept their cookies
		if b, err := os.ReadFile(f); err == nil {
			if clean := withoutCookies(b); !bytes.Equal(clean, b) {
				if err := atomicfile.Write(f, clean, 0o600); err != nil {
					log.Printf("removing cookies from %s: %v", f, err)
				}
			}
		}
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	for _, f := range files {
		var st S
		var id struct {
			ID string `json:"id"`
		}
		b, err := atomicfile.ReadCapped(f, maxStateFile)
		if err != nil || json.Unmarshal(b, &st) != nil || json.Unmarshal(b, &id) != nil || id.ID == "" {
			log.Printf("unreadable state %s, set aside", f)
			setAsideWithoutCookies(f, b)
			broken++
			continue
		}
		if why := unsafeState(b); why != "" {
			log.Printf("state %s refused, set aside: %s", f, why)
			setAsideWithoutCookies(f, b)
			broken++
			continue
		}
		out = append(out, st)
	}
	return out, broken
}

// maxStateFile is the most a saved state, settings or recipe file may be: far above
// what the engine writes, so a planted multi-GB file is not read into memory.
const maxStateFile = 64 << 20

var plainID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// unsafeState says why a saved state, read from a file anyone who can write the data
// folder could have planted, is not taken: an id or file name that is a path (the
// state, the .part and the file are all named from them), or a folder that is a place
// downloads must not go (the same refusal as adding one). "" when it is fine.
func unsafeState(b []byte) string {
	var m struct {
		ID       string `json:"id"`
		Dir      string `json:"dir"`
		Filename string `json:"filename"`
		Name     string `json:"name"`
		Folder   *struct {
			Into, Out, MoveOut string
		} `json:"folder"`
	}
	if json.Unmarshal(b, &m) != nil {
		return ""
	}
	if !plainID.MatchString(m.ID) {
		return "its id is not a plain id"
	}
	for _, n := range []string{m.Filename, m.Name} {
		if strings.ContainsAny(n, `/\:`) || n == ".." || n == "." {
			return "its file name is a path"
		}
	}
	dirs := []string{m.Dir}
	if m.Folder != nil {
		dirs = append(dirs, m.Folder.Into, m.Folder.Out, m.Folder.MoveOut)
	}
	for _, d := range dirs {
		if d == "" {
			continue
		}
		if err := refuseDir(d); err != nil {
			return err.Error()
		}
	}
	// doMove clears moveOut with RemoveAll: it must not be a folder the
	// download or its extraction lives in or under (a user folder written there).
	// shortcut: no check that it carries the engine's name; a state file can still point it at an empty-looking folder of its own.
	if m.Folder != nil && m.Folder.MoveOut != "" {
		// Also as the folders really are: a junction on the destination drive may have been
		// pointed at the source since the move was cut short.
		real := func(p string) string {
			p = filepath.Clean(p)
			if isDrivePath(p) && !isRemoteDrive(p) {
				p = resolved(p)
			}
			return strings.ToLower(p)
		}
		mo, mr := strings.ToLower(filepath.Clean(m.Folder.MoveOut)), real(m.Folder.MoveOut)
		holds := func(d, moveOut string) bool {
			return d != "." && (d == moveOut || strings.HasPrefix(d, moveOut+`\`))
		}
		for _, d := range []string{m.Dir, m.Folder.Into, m.Folder.Out} {
			if d == "" {
				continue
			}
			if holds(strings.ToLower(filepath.Clean(d)), mo) || holds(real(d), mr) {
				return "its move folder holds its own files"
			}
		}
	}
	return ""
}
