package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"downloadmanagersquared/engine/internal/setup"
	"downloadmanagersquared/engine/internal/winutil"
)

// fakeInstall stands in for install.Layout: it only records what was asked.
type fakeInstall struct {
	dir                             string
	removeErr                       error
	unregistered, removed, restored bool
	wiped                           string
}

func (f *fakeInstall) WipeLater(data string) error { f.wiped = data; return nil }

func (f *fakeInstall) Engine() string         { return filepath.Join(f.dir, "dms-engine.exe") }
func (f *fakeInstall) Unregister() error      { f.unregistered = true; return nil }
func (f *fakeInstall) RemoveLater() error     { f.removed = true; return f.removeErr }
func (f *fakeInstall) Restore(_ string) error { f.restored = true; return nil }

// dataFolder is a data folder with a saved file in it.
func dataFolder(t *testing.T) string {
	data := filepath.Join(t.TempDir(), "data")
	if err := os.MkdirAll(data, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(data, "settings.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	return data
}

func TestUninstallKeepsDataWhileEngineRuns(t *testing.T) {
	data := dataFolder(t)
	l := &fakeInstall{dir: t.TempDir()}
	// The engine answered but did not exit within the wait.
	err := removeInstall(l, data, true, func() (bool, bool) { return true, false })
	if err == nil {
		t.Error("no error, want one saying DMS² is still running")
	} else if !errors.Is(err, setup.ErrKept) {
		t.Errorf("%v: want setup.ErrKept, so the window says DMS² is not uninstalled", err)
	}
	if l.unregistered || l.removed {
		t.Errorf("unregistered %v, removed %v: want nothing touched while the engine runs", l.unregistered, l.removed)
	}
	if _, err := os.Stat(filepath.Join(data, "settings.json")); err != nil {
		t.Errorf("data folder wiped while the engine runs: %v", err)
	}
}

func TestCancelledElevationKeepsData(t *testing.T) {
	data := dataFolder(t)
	l := &fakeInstall{dir: t.TempDir(), removeErr: winutil.ErrElevationDeclined}
	err := removeInstall(l, data, true, func() (bool, bool) { return true, true })
	if err == nil {
		t.Error("no error, want the declined prompt")
	} else if !errors.Is(err, setup.ErrKept) {
		t.Errorf("%v: want setup.ErrKept, so the window says DMS² is not uninstalled", err)
	}
	if !l.restored {
		t.Error("registrations not restored")
	}
	if _, err := os.Stat(filepath.Join(data, "settings.json")); err != nil {
		t.Errorf("data folder wiped although DMS² stays installed: %v", err)
	}
}

// The program files go only once this process has exited, and may not go at
// all (an exe held open): the data waits for them.
func TestWipeWaitsForTheProgramFiles(t *testing.T) {
	data := dataFolder(t)
	l := &fakeInstall{dir: t.TempDir()}
	if err := removeInstall(l, data, true, func() (bool, bool) { return true, true }); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(data, "settings.json")); err != nil {
		t.Errorf("data folder wiped before the program files are gone: %v", err)
	}
	if l.wiped != data {
		t.Errorf("WipeLater got %q, want %q", l.wiped, data)
	}
}
