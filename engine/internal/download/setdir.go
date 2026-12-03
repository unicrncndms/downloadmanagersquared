package download

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
)

// SetDir moves an unfinished download's partial file into dir and makes it the
// folder the file is saved in. Only a download that isn't running takes it
// (paused, queued or failed): a running one has the file open, so the UI asks
// for a pause first. A Download as folder moves with SetFolderInto instead.
// The move is move.go's: a rename on one drive, a copy of the allocated ranges
// across drives; one that fails changes nothing.
func (d *Download) SetDir(dir string) error {
	if !filepath.IsAbs(dir) || filepath.VolumeName(dir) == "" {
		return errors.New("not a folder: " + dir)
	}
	dir = filepath.Clean(dir)
	d.mvmu.Lock() // not while a run's relocate or another move has the file
	defer d.mvmu.Unlock()
	d.mu.Lock()
	switch {
	case d.st.Status == StatusCompleted:
		d.mu.Unlock()
		return errors.New("the download is complete")
	case d.folderOnLocked() || d.st.Folder != nil && d.st.Folder.On:
		d.mu.Unlock()
		return errors.New("a download as folder moves with its Extract into folder")
	case d.running:
		d.mu.Unlock()
		return errors.New("pause the download first")
	case strings.EqualFold(dir, d.st.Dir):
		d.mu.Unlock()
		return nil
	}
	if d.parked != nil {
		d.mu.Unlock()
		d.dropParked() // its .part can't move while open
		d.mu.Lock()
	}
	d.reconcileRenameLocked() // a cut-short rename of an earlier move
	if strings.EqualFold(dir, d.st.Dir) {
		d.mu.Unlock()
		d.changed()
		return nil
	}
	oldDir, oldName := d.st.Dir, d.st.Filename
	m := &move{target: dir, oldPart: d.partPath(), partName: d.st.Filename, hasPart: d.st.Allocated, movePart: d.st.MovePart}
	d.mu.Unlock()
	err := d.doMove(context.Background(), m)
	d.mu.Lock()
	d.st.MovePart = ""
	if err != nil {
		d.st.RenamePart = ""
		d.mu.Unlock()
		d.changed()
		return err
	}
	d.st.RenamePart = ""
	d.st.Dir = dir
	if m.newPart != "" {
		d.st.Dir = filepath.Dir(m.newPart)
		d.st.Filename = strings.TrimSuffix(filepath.Base(m.newPart), partSuffix)
	}
	d.mu.Unlock()
	d.changed()
	if err := d.save(); err != nil {
		// Put back, the state still on disk is right. If it can't be, the partial and its plan stay as they are.
		d.mu.Lock()
		if m.undo() == nil {
			d.st.Dir, d.st.Filename = oldDir, oldName
		} else {
			d.st.RenamePart = m.newPart
		}
		d.mu.Unlock()
		d.changed()
		return err
	}
	m.removeOld()
	return nil
}
