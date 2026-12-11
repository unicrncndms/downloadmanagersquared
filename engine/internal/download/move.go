package download

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"

	"downloadmanagersquared/engine/internal/guard"
	"downloadmanagersquared/engine/internal/winutil"
)

// Moving a Download as folder's extraction folder while it downloads (ticket
// 07). The output folder and the .part go together into the new folder: on
// the same drive by renaming them, on another by copying them (only the
// .part's allocated bytes) and deleting the old copies. A move happens with
// nothing open: a running download restarts around it, keeping its Slot, and
// does it first thing in its next run.

// sameDrive: a and b are on one volume, so moving between them is a rename.
// Tests make it false to move between "drives" on one.
var sameDrive = func(a, b string) bool {
	return strings.EqualFold(filepath.VolumeName(a), filepath.VolumeName(b))
}

// duringMove is called once a move between drives has copied everything,
// before the old copies go; tests set it.
var duringMove func(oldPart, newPart string)

const (
	inUseNote  = "Couldn't move: a file in it is in use"
	moveMarker = ".dms-move-copy" // inside the folder a move copies to, while it is being copied: only a folder that has it is ours to delete
	movedTomb  = ".dms-moved"     // an old output folder on its way out after a copy
)

// moveToLocked starts moving the extraction to dir, with d.mu held; it
// unlocks. A running download restarts and moves first thing; a stopped one
// moves now when it is a rename, else when it next runs (a copy can take
// longer than a request).
func (d *Download) moveToLocked(dir string) error {
	f := d.st.Folder
	if strings.EqualFold(dir, f.Into) {
		// Where it already is: a pending move is called off.
		f.Moving, f.MoveError = "", ""
		d.mu.Unlock()
		d.changed()
		return nil
	}
	f.Moving, f.MoveError = dir, ""
	running := d.running
	copying := d.copyingLocked(dir)
	d.mu.Unlock()
	switch {
	case running:
		d.restart()
	case !copying:
		err := d.relocate(context.Background())
		d.changed()
		return err
	}
	d.changed()
	return nil
}

// copyingLocked: moving into dir copies something, the folder or the .part,
// to another drive.
func (d *Download) copyingLocked(dir string) bool {
	f := d.st.Folder
	return f.Out != "" && !sameDrive(f.Out, dir) || d.st.Allocated && !sameDrive(d.partPath(), dir)
}

// relocate does a pending move, or puts a .part left on another drive than
// the folder it extracts into next to it. Nothing may have the files open.
// A move that fails leaves everything where it was and says why in
// Folder.MoveError; one stopped partway is tried again next time.
func (d *Download) relocate(ctx context.Context) error {
	// One move at a time: a stopped download's rename and a run starting
	// after a Resume would otherwise both move the same files.
	d.mvmu.Lock()
	defer d.mvmu.Unlock()
	d.mu.Lock()
	f := d.st.Folder
	if !d.folderOnLocked() {
		// A regular download resumes in its original folder after an interrupted copy.
		part := d.st.MovePart
		if d.reconcileRenameLocked() {
			d.mu.Unlock()
			d.changed()
			return nil
		}
		d.mu.Unlock()
		if part != "" {
			if err := os.Remove(part); err == nil || errors.Is(err, fs.ErrNotExist) {
				d.mu.Lock()
				d.st.MovePart = ""
				d.mu.Unlock()
				d.changed()
			}
		}
		return nil
	}
	target := f.Moving
	if target == "" && f.Out == "" && d.moveNeededLocked() {
		target = f.Into // the .part goes next to where it extracts
	}
	if target == "" {
		d.mu.Unlock()
		return nil
	}
	set := d.set
	if d.parked != nil || set != nil {
		d.mu.Unlock()
		if set != nil {
			defer set.Hold()() // the Set's handles on every part and on the output folder
		}
		d.dropParked() // its .part can't move while open
		d.mu.Lock()
	}
	m := &move{
		target: target, oldOut: f.Out, oldPart: d.partPath(), partName: d.st.Filename, hasPart: d.st.Allocated,
		moveOut: f.MoveOut, movePart: d.st.MovePart, renameOut: f.RenameOut, renamePart: d.st.RenamePart,
	}
	copying := d.copyingLocked(target)
	d.moving = copying
	d.mu.Unlock()
	if copying {
		d.changed()
	}

	err := guard.Call("moving the files", func() error { return d.doMove(ctx, m) }) // a panic is a failed move: reconciled below

	d.mu.Lock()
	d.moving = false
	if errors.Is(err, guard.ErrInternal) {
		// Cut short like a crash, maybe after a rename: the records stay, so the next run adopts or undoes it.
		d.mu.Unlock()
		d.changed()
		return err
	}
	d.st.MovePart = ""
	if f = d.st.Folder; f == nil {
		// Gone meanwhile (the mode can't go off once anything is freed, but
		// a move of only the .part can happen before).
		d.mu.Unlock()
		return err
	}
	switch {
	case err == nil:
		f.Into, f.Moving, f.MoveError, f.MoveOut, f.RenameOut, d.st.RenamePart = target, "", "", "", "", ""
		if m.newOut != "" {
			f.Out, f.Made = m.newOut, true
		}
		d.st.Dir = target
		if m.newPart != "" {
			d.st.Filename = strings.TrimSuffix(filepath.Base(m.newPart), partSuffix)
		}
	case ctx.Err() != nil:
		// Stopped partway: its copies are gone (undo), and it is tried
		// again when the download next runs.
		f.MoveOut, f.RenameOut, d.st.RenamePart = "", "", ""
	default:
		f.Moving, f.MoveError, f.MoveOut, f.RenameOut, d.st.RenamePart = "", err.Error(), "", "", ""
		log.Printf("download %s: %v", d.st.ID, err)
	}
	d.mu.Unlock()
	d.changed()
	if err == nil {
		// The new place on disk first: a crash after the delete would leave
		// a saved state pointing at what is gone.
		if serr := d.save(); serr != nil {
			log.Printf("download %s: leaving the old copy, as the move can't be saved: %v", d.ID(), serr)
		} else {
			// The state now says the copy is the folder: only now is it no longer ours to clear, so a crash before this finds the marker.
			if m.copiedOut && m.newOut != "" {
				os.Remove(filepath.Join(m.newOut, moveMarker))
			}
			m.removeOld()
		}
	}
	return err
}

// move is one move of the output folder and the .part into target.
type move struct {
	target          string
	oldOut, oldPart string // "" / unused when there is none
	partName        string // the .part's name without its suffix
	hasPart         bool
	moveOut         string // where an earlier try copied to, from the saved state
	movePart        string
	renameOut       string // where an earlier try was to rename to: ours only once the old path is gone
	renamePart      string
	newOut, newPart string
	copiedOut       bool
	copiedPart      bool
	renamedOut      bool
	renamedPart     bool
}

func moveError(err error) error {
	// Shown to the user as they are, like the pause messages.
	if inUse(err) {
		return errors.New(inUseNote) //lint:ignore ST1005 a sentence for the user
	}
	return fmt.Errorf("Couldn't move: %w", err) //lint:ignore ST1005 a sentence for the user
}

// movePartNoReplace moves a completed Set part on the same volume. The
// destination must be free when Windows performs the move.
func movePartNoReplace(src, dst string) error {
	pathPtr := func(p string) (*uint16, error) {
		// Like os.Rename, support extended-length paths on drives and shares.
		if len(p) >= 248 && !strings.HasPrefix(p, `\\?\`) && !strings.HasPrefix(p, `\\.\`) {
			full, err := windows.FullPath(p)
			if err != nil {
				return nil, err
			}
			p = `\\?\` + full
			if share, ok := strings.CutPrefix(full, `\\`); ok {
				p = `\\?\UNC\` + share
			}
		}
		return windows.UTF16PtrFromString(p)
	}
	from, err := pathPtr(src)
	if err != nil {
		return err
	}
	to, err := pathPtr(dst)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(from, to, 0)
}

var errNotMarked = errors.New("the folder an earlier try copied to is not marked as the engine's, so it is not cleared")

// clearMoveOut deletes the folder an earlier move copied to, when it is the
// engine's own: an absolute folder that is not the one being moved (or above or
// inside it, junctions followed) and that still holds the marker the move put
// there. A saved path that names anything else, a user's folder, a drive's
// root, is left alone.
func clearMoveOut(moveOut, source string) error {
	if !filepath.IsAbs(moveOut) || filepath.Dir(moveOut) == moveOut {
		return errors.New("the folder an earlier try copied to is not a folder of its own: not cleared")
	}
	if fi, err := os.Lstat(filepath.Join(moveOut, moveMarker)); err != nil || !fi.Mode().IsRegular() {
		if os.IsNotExist(err) && !exists(moveOut) {
			return nil // gone already
		}
		return errNotMarked
	}
	if holdsSource(moveOut, source) || holdsSource(source, moveOut) {
		return errors.New("the folder an earlier try copied to is the folder being moved: not cleared")
	}
	os.RemoveAll(moveOut)
	return nil
}

// holdsSource is whether moveOut, as the folders really are (junctions followed
// through its existing parents), is oldOut or lies under it.
func holdsSource(moveOut, oldOut string) bool {
	if oldOut == "" || !exists(oldOut) {
		return false
	}
	real := func(p string) string {
		p = filepath.Clean(p)
		rest := ""
		for {
			if r, err := winutil.RealPath(p); err == nil {
				return strings.ToLower(filepath.Join(r, rest))
			}
			parent := filepath.Dir(p)
			if parent == p {
				return strings.ToLower(filepath.Join(p, rest))
			}
			rest, p = filepath.Join(filepath.Base(p), rest), parent
		}
	}
	mo, src := real(moveOut), real(oldOut)
	return mo == src || strings.HasPrefix(mo, src+`\`)
}

func (d *Download) doMove(ctx context.Context, m *move) error {
	if m.adopt() {
		return nil
	}
	// What an earlier try left half-copied.
	if m.moveOut != "" {
		if err := clearMoveOut(m.moveOut, m.oldOut); err != nil {
			if errors.Is(err, errNotMarked) {
				log.Printf("download %s: %v: left as it is", d.st.ID, err) // not ours: the copy goes to a new folder
			} else {
				return moveError(err)
			}
		}
	}
	if m.movePart != "" {
		os.Remove(m.movePart)
	}
	// An earlier try renamed them (nothing is left at the old path): they are there already.
	partThere := m.hasPart && m.renamePart != "" && !exists(m.oldPart) && exists(m.renamePart)
	outThere := m.oldOut != "" && m.renameOut != "" && !exists(m.oldOut) && exists(m.renameOut)
	if err := os.MkdirAll(m.target, 0o755); err != nil {
		return moveError(err)
	}
	m.copiedOut = m.oldOut != "" && !sameDrive(m.oldOut, m.target)
	copyingPart := m.hasPart && !sameDrive(m.oldPart, m.target)
	if m.copiedOut {
		// Copying would work around a file held open, but the old folder
		// couldn't be deleted after: find out first, as a rename would.
		if err := os.Rename(m.oldOut, m.oldOut+movedTomb); err != nil {
			return moveError(err)
		}
		if err := os.Rename(m.oldOut+movedTomb, m.oldOut); err != nil {
			return moveError(err)
		}
	}
	var need int64
	if m.copiedOut {
		need += treeSize(m.oldOut)
	}
	if copyingPart {
		need += allocatedSize(m.oldPart)
	}
	if need > 0 {
		if err := checkSpace(m.target, need); err != nil {
			return errors.New("Couldn't move: " + strings.TrimPrefix(err.Error(), "Paused: "))
		}
	}
	if m.oldOut != "" {
		m.newOut = filepath.Join(m.target, uniqueName(m.target, filepath.Base(m.oldOut), ""))
	}
	if m.hasPart {
		m.newPart = filepath.Join(m.target, uniqueName(m.target, m.partName, "", partSuffix)+partSuffix)
	}
	if partThere {
		m.newPart, m.renamedPart = m.renamePart, true
	}
	if outThere {
		m.newOut, m.renamedOut = m.renameOut, true
	}
	if m.copiedOut {
		// Made here and saved before copying, so a crash midway knows what to clear up, and only what this made is cleared.
		for range claimTries {
			err := os.Mkdir(m.newOut, 0o755)
			if !errors.Is(err, fs.ErrExist) {
				if err != nil {
					return moveError(err)
				}
				break
			}
			m.newOut = filepath.Join(m.target, uniqueName(m.target, filepath.Base(m.oldOut), ""))
		}
		if err := os.WriteFile(filepath.Join(m.newOut, moveMarker), nil, 0o600); err != nil {
			os.Remove(m.newOut)
			return moveError(err)
		}
		d.mu.Lock()
		d.st.Folder.MoveOut = m.newOut
		d.mu.Unlock()
		d.changed()
	}

	// The .part first: a folder held open is what usually stops a move, and
	// a .part is simply put back.
	if m.hasPart && !partThere {
		var err error
		if copyingPart {
			err = copySparse(ctx, m.oldPart, m.newPart, func() {
				d.mu.Lock()
				d.st.MovePart = m.newPart
				d.mu.Unlock()
				d.changed()
			})
			m.copiedPart = err == nil
		} else {
			// The intent is saved before the rename takes the old path, but owns nothing: a file may be at the name.
			var path string
			path, err = renameFree(m.oldPart, m.target, m.partName, partSuffix, func(path string) error {
				d.mu.Lock()
				d.st.RenamePart = path
				d.mu.Unlock()
				return d.save()
			})
			if err == nil {
				m.newPart, m.renamedPart = path, true
			}
		}
		if err != nil {
			m.undo()
			return moveError(err)
		}
	}
	if m.oldOut != "" && !outThere {
		var err error
		if m.copiedOut {
			err = copyTree(ctx, m.oldOut, m.newOut)
		} else {
			var path string
			path, err = renameFree(m.oldOut, m.target, filepath.Base(m.oldOut), "", func(path string) error {
				d.mu.Lock()
				d.st.Folder.RenameOut = path
				d.mu.Unlock()
				return d.save()
			})
			if err == nil {
				m.newOut, m.renamedOut = path, true
			}
		}
		if err != nil {
			m.undo()
			return moveError(err)
		}
	}
	if duringMove != nil && (m.copiedOut || m.copiedPart) {
		duringMove(m.oldPart, m.newPart)
	}
	return nil
}

// adopt takes an earlier try's copies as they are when it got as far as
// deleting the old copies (a crash before its state was saved): the copy was
// complete by then.
func (m *move) adopt() bool {
	if m.moveOut == "" && m.movePart == "" {
		return false
	}
	gone := m.oldOut != "" && m.moveOut != "" && !exists(m.oldOut) ||
		m.hasPart && m.movePart != "" && !exists(m.oldPart)
	if !gone || m.moveOut != "" && !exists(m.moveOut) || m.movePart != "" && !exists(m.movePart) {
		return false
	}
	m.newOut, m.newPart = m.oldOut, ""
	if m.moveOut != "" {
		m.newOut, m.copiedOut = m.moveOut, true
		os.Remove(filepath.Join(m.moveOut, moveMarker)) // the copy was complete: it is the folder now
	}
	if m.hasPart {
		m.newPart = m.oldPart
		if m.movePart != "" {
			m.newPart, m.copiedPart = m.movePart, true
		}
	}
	return true
}

// undo puts back what a failed move did. It reports a rename that could not be put back.
func (m *move) undo() error {
	var err error
	switch {
	case m.renamedOut:
		err = movePartNoReplace(m.newOut, m.oldOut)
	case m.copiedOut && m.newOut != "":
		os.RemoveAll(m.newOut)
	}
	switch {
	case m.renamedPart:
		err = errors.Join(err, movePartNoReplace(m.newPart, m.oldPart))
	case m.copiedPart && m.newPart != "":
		os.Remove(m.newPart)
	}
	return err
}

// reconcileRenameLocked settles a same-volume rename a restart cut short, for
// a download that is not a folder: if the .part is gone from its old path and
// is at the planned one, it is there now. Otherwise the plan owned nothing and
// is dropped, whatever is at its path staying. It reports an adoption.
func (d *Download) reconcileRenameLocked() bool {
	rp := d.st.RenamePart
	if rp == "" {
		return false
	}
	d.st.RenamePart = ""
	if d.st.Allocated && !exists(d.partPath()) && exists(rp) {
		d.st.Dir, d.st.Filename = filepath.Dir(rp), strings.TrimSuffix(filepath.Base(rp), partSuffix)
		return true
	}
	return false
}

// removeOld deletes what was copied once the move is saved. The old folder
// is renamed out of the way first, so a crash midway leaves no half-deleted
// folder that could be taken for the real one.
func (m *move) removeOld() {
	if m.copiedOut {
		tomb := m.oldOut + movedTomb
		if exists(m.oldOut) {
			if err := os.Rename(m.oldOut, tomb); err != nil {
				log.Printf("leaving the old folder %s: %v", m.oldOut, err)
				tomb = ""
			}
		}
		if m.copiedPart {
			removeLogged(m.oldPart, os.Remove)
		}
		if tomb != "" {
			removeLogged(tomb, os.RemoveAll)
		}
		return
	}
	if m.copiedPart {
		removeLogged(m.oldPart, os.Remove)
	}
}

func removeLogged(path string, remove func(string) error) {
	if err := remove(path); err != nil {
		log.Printf("after a move, leaving %s: %v", path, err)
	}
}

func inUse(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_ACCESS_DENIED) ||
		errors.Is(err, windows.ERROR_LOCK_VIOLATION)
}

// treeSize is the bytes of the files under dir.
func treeSize(dir string) int64 {
	var n int64
	filepath.WalkDir(dir, func(_ string, e fs.DirEntry, err error) error {
		if err == nil && e.Type().IsRegular() {
			if fi, err := e.Info(); err == nil {
				n += fi.Size()
			}
		}
		return nil
	})
	return n
}

// allocatedSize is the bytes of a sparse file that take up space.
func allocatedSize(path string) int64 {
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()
	rs, err := winutil.AllocatedRanges(f)
	if err != nil {
		fi, err := f.Stat()
		if err != nil {
			return 0
		}
		return fi.Size()
	}
	var n int64
	for _, r := range rs {
		n += r.End - r.Start
	}
	return n
}

// copyTree copies the folder src to dst, which mustn't exist: files with
// their modification times and read-only flags, and empty folders.
func copyTree(ctx context.Context, src, dst string) error {
	type dirTime struct {
		path string
		t    time.Time
	}
	var dirs []dirTime
	err := filepath.WalkDir(src, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		to := filepath.Join(dst, rel)
		fi, err := e.Info()
		if err != nil {
			return err
		}
		switch {
		case e.IsDir():
			dirs = append(dirs, dirTime{to, fi.ModTime()})
			return os.MkdirAll(to, 0o755)
		case e.Type().IsRegular():
			return copyFile(ctx, p, to, fi)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for i := len(dirs) - 1; i >= 0; i-- { // deepest first: filling a folder changes its time
		os.Chtimes(dirs[i].path, dirs[i].t, dirs[i].t)
	}
	return nil
}

// moveBuf is the copy buffer of a move: a multi-GB file would otherwise be read and written 32 KiB at a time.
const moveBuf = 1 << 20

func copyFile(ctx context.Context, src, dst string, fi fs.FileInfo) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	// The writer hides os.File's ReadFrom, which on Windows copies in 32 KiB and
	// ignores the buffer. The buffer is no bigger than the file (+1: CopyBuffer panics on none).
	buf := make([]byte, min(fi.Size()+1, moveBuf))
	_, err = io.CopyBuffer(struct{ io.Writer }{out}, ctxReader{ctx, in}, buf)
	if err == nil {
		// On disk before removeOld deletes the original.
		err = out.Sync()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	// The Mark of the Web is a stream of its own: copying the data leaves it behind.
	if mark, err := os.ReadFile(src + ":Zone.Identifier"); err == nil {
		os.WriteFile(dst+":Zone.Identifier", mark, 0o666) // a volume without streams: no mark to keep
	}
	os.Chtimes(dst, fi.ModTime(), fi.ModTime())
	if fi.Mode().Perm()&0o200 == 0 {
		os.Chmod(dst, 0o444) // read-only
	}
	return nil
}

// copySparse copies the sparse file src to dst, which mustn't exist: only
// its allocated ranges are read and written, the rest stays a hole.
func copySparse(ctx context.Context, src, dst string, created func()) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	fi, err := in.Stat()
	if err != nil {
		return err
	}
	rs, err := winutil.AllocatedRanges(in)
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	if created != nil {
		created()
	}
	err = func() error {
		if err := winutil.SetSparse(out, true); err != nil {
			return err
		}
		if err := out.Truncate(fi.Size()); err != nil {
			return err
		}
		buf := make([]byte, min(fi.Size()+1, moveBuf)) // shared by the ranges
		for _, r := range rs {
			w := io.NewOffsetWriter(out, r.Start)
			if _, err := io.CopyBuffer(w, ctxReader{ctx, io.NewSectionReader(in, r.Start, r.End-r.Start)}, buf); err != nil {
				return err
			}
		}
		return out.Sync()
	}()
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(dst)
	}
	return err
}

// moveRefetchLocked is what a move now would download again: the bytes freed of
// Entries not done, a large Entry under way, which starts over after it.
func (d *Download) moveRefetchLocked() int64 {
	fr := d.fold
	if fr == nil {
		fr = d.parked
	}
	if fr == nil || fr.arc == nil {
		return 0
	}
	f := d.st.Folder
	done := map[int64]bool{}
	for _, s := range f.Done {
		done[s] = true
	}
	var n int64
	for _, e := range fr.arc.Entries {
		if done[e.Start] {
			continue
		}
		for _, r := range f.Freed {
			n += max(0, min(r.End, e.End)-max(r.Start, e.Start))
		}
	}
	return n
}
