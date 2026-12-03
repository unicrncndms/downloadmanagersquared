package download

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// claimRace is a test seam: called after a name was picked and before it is
// claimed, where another program could take it.
var claimRace func(path string)

// claimTries bounds the retries after a name was taken meanwhile.
const claimTries = 100

// createExclusive creates dir/name+suffix without ever opening a file that is
// already there. When the name was taken, pick gives the next one to try.
func createExclusive(dir, name, suffix string, pick func() string) (*os.File, string, error) {
	for range claimTries {
		path := filepath.Join(dir, name+suffix)
		if claimRace != nil {
			claimRace(path)
		}
		f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o644)
		if !errors.Is(err, fs.ErrExist) {
			return f, name, err
		}
		name = pick()
	}
	return nil, name, fs.ErrExist
}

// publish gives the finished src its name in dir. Only the path the user chose
// to replace (replace) may take over a file; any other name is claimed by a
// move that fails when the name is taken, and the next free name is tried.
func publish(src, dir, name, replace string) (string, error) {
	if replace != "" && strings.EqualFold(replace, filepath.Join(dir, name)) {
		final := filepath.Join(dir, name)
		return final, os.Rename(src, final)
	}
	var err error
	for range claimTries {
		final := filepath.Join(dir, uniqueName(dir, name, ""))
		if claimRace != nil {
			claimRace(final)
		}
		if err = movePartNoReplace(src, final); !errors.Is(err, fs.ErrExist) {
			return final, err
		}
	}
	return "", err
}

// renameFree moves src to dir/name+suffix without replacing anything there;
// when the name is taken it goes to the next free one. before runs ahead of
// each try with the path about to be taken (nil for none): the move's intent.
func renameFree(src, dir, name, suffix string, before func(path string) error) (string, error) {
	var err error
	for range claimTries {
		path := filepath.Join(dir, name+suffix)
		if before != nil {
			if err = before(path); err != nil {
				return "", err
			}
		}
		if claimRace != nil {
			claimRace(path)
		}
		if err = movePartNoReplace(src, path); !errors.Is(err, fs.ErrExist) {
			return path, err
		}
		name = uniqueName(dir, name, "", suffix)
	}
	return "", err
}
