package torrent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/anacrolix/torrent/metainfo"

	"downloadmanagersquared/engine/internal/download"
	"downloadmanagersquared/engine/internal/winutil"
)

// What a torrent does about a file already at one of its paths that is not its
// own: the "If the file exists" setting's values, and the answers to its question.
const (
	ExistsRename    = "rename"    // keep both: the torrent goes under another name (name (1))
	ExistsOverwrite = "overwrite" // setting only: warn, then replace
	ExistsReplace   = "replace"   // the file goes to the Recycle Bin, the torrent downloads in its place
	ExistsCheck     = "check"     // hash the file whole; used if every piece passes, left as it is if not
	ExistsSkip      = "skip"      // the torrent is not downloaded
	ExistsAsk       = "ask"       // setting only: ask each time
)

// recycle is a var for tests.
var recycle = winutil.Recycle

func (s *Session) onExists() string {
	if s.cfg.OnExists == nil {
		return ExistsRename
	}
	return cmp.Or(s.cfg.OnExists(), ExistsRename)
}

// rootLocked is the torrent's name on disk: its own, unless it was renamed to
// keep a file already there. A one-file torrent with no name is stored under
// its info hash, so that is the path its conflicts and ownership are about.
func (t *Torrent) rootLocked(info *metainfo.Info) string {
	if root := cmp.Or(t.st.Root, diskName(info)); root != "" || info.IsDir() {
		return root
	}
	return t.noName
}

func exists(p string) bool { _, err := os.Lstat(p); return err == nil }

// conflictsLocked are the indexes of the files whose path, or its .part, holds
// something the torrent may not write: not its own, or a .part of its own
// longer than the file (trailing bytes the storage would keep). A skipped file
// counts only when a piece it shares with a chosen file would be written into it.
func (t *Torrent) conflictsLocked(info *metainfo.Info, paths []string, skip []int) []int {
	files := info.UpvertedFiles()
	skipped := skipSet(skip)
	written := make([]bool, info.NumPieces())
	for i := range files {
		if !has(skipped, i) {
			for p := files[i].BeginPieceIndex(info.PieceLength); p < files[i].EndPieceIndex(info.PieceLength) && p < len(written); p++ {
				written[p] = true
			}
		}
	}
	var out []int
	for i, p := range paths {
		if p == "" {
			continue
		}
		part, perr := os.Lstat(p + ".part")
		if perr != nil && !exists(p) {
			continue
		}
		if slices.Contains(t.st.Owned, p) && (perr != nil || part.Size() <= files[i].Length) {
			continue
		}
		if has(skipped, i) && !slices.Contains(written[min(files[i].BeginPieceIndex(info.PieceLength), len(written)):min(files[i].EndPieceIndex(info.PieceLength), len(written))], true) {
			continue
		}
		out = append(out, i)
	}
	return out
}

// claimLocked settles, before the storage opens, which files on disk are the
// torrent's. Files already there that are not its own follow Exists or the
// setting (OnExists, read by the caller). ok false: the torrent stopped, failed or waits for the
// answer to ask (with overwrite: the setting is to overwrite).
func (t *Torrent) claimLocked(info *metainfo.Info, setting string) (ok bool, ask string, overwrite bool) {
	dir := t.st.Dir
	paths := diskPaths(dir, t.rootLocked(info), info)
	if t.st.legacy { // kept no record: its chosen files are its own if it ran; the rest follows the setting
		t.st.legacy = false
		t.st.Owned = legacyOwned(paths, t.st.Skip, t.ranLocked(info))
	}
	fail := func(msg string) (bool, string, bool) {
		t.dropLocked()
		t.st.Status, t.st.Error = download.StatusFailed, msg
		return false, "", false
	}
	if conflicts := t.conflictsLocked(info, paths, t.st.Skip); len(conflicts) > 0 {
		rel, _ := filepath.Rel(dir, paths[conflicts[0]])
		here := `"` + rel + `" is already in ` + dir
		if n := len(conflicts) - 1; n > 0 {
			here += fmt.Sprintf(", and %d more of its files", n)
		}
		here += "."
		how := cmp.Or(t.st.Exists, setting)
		t.st.Exists = "" // an answer is for the files there now, not for later ones
		files := info.UpvertedFiles()
		switch how {
		case ExistsRename:
			root := t.rootLocked(info)
			if root == "" {
				return fail(here + " The torrent has no name to number.")
			}
			if info.IsDir() {
				root = download.UniqueName(dir, root, "")
			} else {
				root = download.UniqueName(dir, root, "", ".part")
			}
			t.st.Root, t.st.Name = root, root
			paths = diskPaths(dir, root, info)
		case ExistsReplace:
			for _, i := range conflicts { // the question named a file: a folder (or link) there is not replaced
				for _, p := range []string{paths[i], paths[i] + ".part"} {
					if fi, err := os.Lstat(p); err == nil && !fi.Mode().IsRegular() {
						rel, _ := filepath.Rel(dir, p)
						return fail(`"` + rel + `" is not a file, so it was not replaced. It was left as it is.`)
					}
				}
			}
			for _, i := range conflicts {
				for _, p := range []string{paths[i], paths[i] + ".part"} {
					if err := recycle(p); err != nil && !errors.Is(err, os.ErrNotExist) {
						return fail(fmt.Sprintf("%s could not be replaced: %v", here, err))
					}
				}
			}
		case ExistsCheck:
			for _, i := range conflicts {
				// Only a whole file is checked: the storage reads a .part first and would
				// keep a longer file's trailing bytes.
				if fi, err := os.Lstat(paths[i]); err != nil || !fi.Mode().IsRegular() || fi.Size() != files[i].Length || exists(paths[i]+".part") {
					rel, _ := filepath.Rel(dir, paths[i])
					return fail(`"` + rel + `" can't be checked: it is not a whole file of the size the torrent has. It was left as it is.`)
				}
				t.st.Owned = append(t.st.Owned, paths[i])
				t.st.Adopted = append(t.st.Adopted, paths[i])
			}
		case ExistsSkip:
			return fail("Not downloaded: " + here)
		default: // ask, or overwrite's warning
			if t.s.cfg.Ask == nil {
				return fail(here)
			}
			t.dropLocked()
			t.st.Status, t.st.Error = download.StatusPaused, here+" Waiting for your answer."
			return false, here, how == ExistsOverwrite
		}
	}
	t.sortPathsLocked(info, paths)
	return true, "", false
}

// sortPathsLocked sorts the paths that are not the torrent's yet, as the
// storage is about to open: something there is someone else's (theirs); a
// path nothing holds becomes the torrent's once the storage writes into it
// (recordWrittenLocked), not before: a file put there meanwhile is not its own.
func (t *Torrent) sortPathsLocked(info *metainfo.Info, paths []string) {
	files := info.UpvertedFiles()
	t.theirs, t.unowned, t.claimed = nil, nil, paths
	for i, p := range paths {
		switch {
		case p == "" || slices.Contains(t.st.Owned, p):
		case exists(p) || exists(p+".part"):
			t.theirs = append(t.theirs, p)
		case files[i].Length == 0: // the storage creates it as it opens
			t.st.Owned = append(t.st.Owned, p)
		default:
			t.unowned = append(t.unowned, i)
		}
	}
}

// recordWrittenLocked makes the files the storage wrote into the torrent's own.
func (t *Torrent) recordWrittenLocked() {
	if t.shared == nil || t.shared.wrote == nil || len(t.unowned) == 0 {
		return
	}
	t.unowned = slices.DeleteFunc(t.unowned, func(i int) bool {
		if t.shared.wrote.file[i].Load() {
			t.st.Owned = append(t.st.Owned, t.claimed[i])
			return true
		}
		return false
	})
}

// ranLocked is whether a state from a version that kept no record of the
// torrent's files shows it ran: it finished, or the kept completion knows its pieces.
func (t *Torrent) ranLocked(info *metainfo.Info) bool {
	if !t.st.Finished.IsZero() {
		return true
	}
	pc := t.s.cfg.Completion
	if pc == nil {
		return false
	}
	// A hybrid torrent added by a v2 magnet is kept under its v1 hash, which the info gives.
	for _, ih := range []metainfo.Hash{t.key, metainfo.HashBytes(t.st.Info)} {
		if !ih.IsZero() && keptAny(pc, ih, info.NumPieces()) {
			return true
		}
	}
	return false
}

// legacyOwned are the files a state that kept no record owns: if it ran, what
// is at its chosen paths, as an older version had it; if not, none: even a
// lone .part may be another program's.
func legacyOwned(paths []string, skip []int, ran bool) []string {
	skipped := skipSet(skip)
	out := []string{}
	if !ran {
		return out
	}
	for i, p := range paths {
		if p != "" && !has(skipped, i) && (exists(p) || exists(p+".part")) {
			out = append(out, p)
		}
	}
	return out
}

// claim is claimLocked as run calls it: false if the torrent left the swarm.
func (t *Torrent) claim(ctx context.Context, info *metainfo.Info) bool {
	var ok, overwrite bool
	var ask string
	setting := t.s.onExists() // read outside t.mu: it asks the engine
	if !t.update(ctx, func() { ok, ask, overwrite = t.claimLocked(info, setting) }) {
		return false
	}
	if ask != "" {
		t.s.cfg.Ask(t, ask, overwrite)
	}
	return ok
}

// AnswerExists settles the question about files already there (Config.Ask):
// one of ExistsRename, ExistsReplace, ExistsCheck or ExistsSkip. The torrent
// queues again and does that at its next start.
func (t *Torrent) AnswerExists(how string) error {
	switch how {
	case ExistsRename, ExistsReplace, ExistsCheck, ExistsSkip:
	default:
		return errors.New("not an answer about a file already there")
	}
	t.mu.Lock()
	if t.active || t.st.Status != download.StatusPaused {
		t.mu.Unlock()
		return errors.New("the torrent no longer waits for that answer")
	}
	t.st.Exists = how
	t.mu.Unlock()
	t.Resume()
	return nil
}

// protectedPiecesLocked are the pieces of files that are not the torrent's
// (a skipped file the user had at its path) or are being adopted: the storage
// must never write them, nor move the file aside on a failed hash (a whole
// check hashes skipped files' pieces too). Called after claim. foreign are
// those of files not the torrent's alone: a passed hash must not promote their
// .part. An adopted file has none, so its pieces promote the torrent's own
// .part beside it as usual.
func (t *Torrent) protectedPiecesLocked(info *metainfo.Info) (protect, foreign []bool) {
	protect, foreign = make([]bool, info.NumPieces()), make([]bool, info.NumPieces())
	files := info.UpvertedFiles()
	for i, p := range diskPaths(t.st.Dir, t.rootLocked(info), info) {
		theirs := p != "" && slices.Contains(t.theirs, p)
		if theirs || p != "" && slices.Contains(t.st.Adopted, p) {
			for k := files[i].BeginPieceIndex(info.PieceLength); k < files[i].EndPieceIndex(info.PieceLength) && k < len(protect); k++ {
				protect[k] = true
				foreign[k] = foreign[k] || theirs
			}
		}
	}
	return protect, foreign
}

// settleAdoptedLocked ends the adoption once the whole check is over: a file
// all of whose pieces passed is the torrent's like any other; one with a piece
// that failed stops the torrent, the file left as it is.
func (t *Torrent) settleAdoptedLocked(info *metainfo.Info, complete []bool) {
	if len(t.st.Adopted) == 0 {
		return
	}
	files := info.UpvertedFiles()
	var bad, shared []string // a failed piece of the file's own; one it shares with another file
	for i, p := range diskPaths(t.st.Dir, t.rootLocked(info), info) {
		if p == "" || !slices.Contains(t.st.Adopted, p) {
			continue
		}
		rel, _ := filepath.Rel(t.st.Dir, p)
		var own, other bool
		for k := files[i].BeginPieceIndex(info.PieceLength); k < files[i].EndPieceIndex(info.PieceLength) && k < len(complete); k++ {
			if !complete[k] {
				start, end := int64(k)*info.PieceLength, min(int64(k+1)*info.PieceLength, info.TotalLength())
				if start >= files[i].TorrentOffset && end <= files[i].TorrentOffset+files[i].Length {
					own = true
				} else {
					other = true
				}
			}
		}
		switch {
		case own:
			bad = append(bad, `"`+rel+`"`)
		case other:
			shared = append(shared, `"`+rel+`"`)
		}
	}
	if len(bad) == 0 && len(shared) == 0 {
		t.st.Adopted = nil
		return
	}
	// The files stay the user's: not deleted with the torrent.
	t.st.Owned = slices.DeleteFunc(slices.Clone(t.st.Owned), func(p string) bool { return slices.Contains(t.st.Adopted, p) })
	t.st.Adopted = nil
	t.dropLocked()
	t.st.Status = download.StatusFailed
	var why []string
	if len(bad) > 0 {
		why = append(why, strings.Join(bad, ", ")+" differs from the torrent: some of its pieces failed the check.")
	}
	if len(shared) > 0 {
		// shortcut: a piece shared with a file not there (or not right) fails as a whole, and is
		// never fetched into the adopted file; upgrade if users need such a torrent completed.
		why = append(why, strings.Join(shared, ", ")+" could not be checked whole: a piece it shares with another file failed.")
	}
	t.st.Error = strings.Join(why, " ") + " It was left as it is."
}
