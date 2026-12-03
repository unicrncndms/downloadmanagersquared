package engine

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"

	"downloadmanagersquared/engine/internal/winutil"
)

var errUnapprovedShare = errors.New("pick a folder on that network share once to allow it")

var mappedShare = winutil.MappedShare

func shareRoot(path string) string {
	path = filepath.Clean(filepath.FromSlash(strings.TrimSpace(path)))
	if !isShare(path) {
		return ""
	}
	volume := strings.ToLower(filepath.VolumeName(path))
	server, name, ok := strings.Cut(strings.TrimPrefix(volume, `\\`), `\`)
	if !ok || server == "" || name == "" || name == "." || name == ".." {
		return ""
	}
	return volume
}

// destinationShare looks up the network share without probing the destination.
func destinationShare(path string) (root string, remote bool) {
	path = filepath.FromSlash(strings.TrimSpace(path))
	if isShare(path) {
		return shareRoot(path), true
	}
	if isDrivePath(path) && isRemoteDrive(path) {
		return shareRoot(mappedShare(filepath.VolumeName(path))), true
	}
	return "", false
}

func (s Settings) allowDestination(dir string) error {
	if root, remote := destinationShare(dir); remote && (root == "" || !slices.Contains(s.NetworkShares, root)) {
		return errUnapprovedShare
	}
	return nil
}

// Keep unresolved mappings in settings. Check approval when using them.
func (s Settings) unapprovedKnownShare(dir string) bool {
	root, remote := destinationShare(dir)
	return remote && root != "" && !slices.Contains(s.NetworkShares, root)
}

func (e *Engine) allowDestination(dir string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.settings.allowDestination(dir)
}

func (e *Engine) cleanDestination(dir string) (string, error) {
	if err := e.allowDestination(dir); err != nil {
		return "", err
	}
	return cleanDir(dir)
}

func (s *Settings) normalizeShares() {
	if s.NetworkShares == nil {
		// Old settings contain no approval list. Preserve existing destinations.
		s.NetworkShares = []string{}
		for _, path := range s.savedDestinations() {
			if root, _ := destinationShare(path); root != "" {
				s.rememberShare(root)
			}
		}
	}
	shares := []string{}
	for _, path := range s.NetworkShares {
		if root := shareRoot(path); root != "" && !slices.Contains(shares, root) {
			shares = append(shares, root)
		}
	}
	s.NetworkShares = shares
}

func (s Settings) savedDestinations() []string {
	out := append([]string{s.SaveDir}, s.FolderDirs...)
	for _, rule := range s.FolderRules {
		out = append(out, rule.Dir)
	}
	return out
}

func (s *Settings) rememberShare(root string) {
	if !slices.Contains(s.NetworkShares, root) {
		s.NetworkShares = append(s.NetworkShares, root)
	}
}

// A picker result is the only RPC-reachable source of new approvals.
func (e *Engine) approvePickedDestination(dir string) (string, error) {
	dir, err := cleanDir(dir)
	if err != nil {
		return "", err
	}
	if root, remote := destinationShare(dir); remote {
		if root == "" {
			return "", errors.New("choose the network path directly because Windows could not identify the mapped share")
		}
		if _, err := e.applySettings(func(s *Settings) { s.rememberShare(root) }); err != nil {
			return "", err
		}
	}
	return dir, nil
}
