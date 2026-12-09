// Package atomicfile writes the engine's files so that a crash or power cut
// leaves either the old file or the new one, never an empty or half-written one.
package atomicfile

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// tmpSuffix marks a file being written; one left over is from an interrupted write.
const tmpSuffix = ".tmp"

// Write replaces path with data: a temp file next to it, flushed to disk, then
// renamed over it. The folder is created if needed.
func Write(path string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + tmpSuffix
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, perm)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}

// WriteJSON writes v as compact JSON with Write.
func WriteJSON(path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return Write(path, b, 0o644)
}

// RemoveStale deletes temp files left below dir by interrupted writes.
func RemoveStale(dir string) {
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(d.Name(), tmpSuffix) {
			os.Remove(p)
		}
		return nil
	})
}

// ReadCapped is os.ReadFile, refusing a file over max bytes before it reads it:
// a file in the data folder can be planted, and a multi-GB one must not be read
// into memory.
func ReadCapped(path string, max int64) ([]byte, error) {
	if fi, err := os.Stat(path); err == nil && fi.Size() > max {
		return nil, fmt.Errorf("%s is %d bytes, over the %d allowed", filepath.Base(path), fi.Size(), max)
	}
	return os.ReadFile(path)
}

// SetAside renames an unreadable file to <path>.broken without replacing an
// earlier one: it goes to <path>.broken-<time> when that name is taken, so the
// older copy, maybe the only good one, stays. It returns the new name.
func SetAside(path string) (string, error) {
	to := path + ".broken"
	if _, err := os.Lstat(to); err == nil {
		to = fmt.Sprintf("%s.broken-%d", path, time.Now().UnixNano())
	}
	return to, os.Rename(path, to)
}
