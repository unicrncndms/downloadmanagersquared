package engine

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func savedSettings(t *testing.T, e *Engine) Settings {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(e.dir, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var s Settings
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatal(err)
	}
	return s
}

// A slow settings write must not hold e.mu: the snapshot, every client and
// each new connection wait on it.
func TestASlowSettingsWriteDoesNotHoldTheEngine(t *testing.T) {
	e, err := open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	inWrite, release := make(chan struct{}), make(chan struct{})
	e.beforeSave = sync.OnceValue(func() error { close(inWrite); <-release; return nil })
	saved := make(chan error)
	go func() {
		_, err := e.applySettings(func(s *Settings) { s.SpeedUnit = SpeedBits })
		saved <- err
	}()
	<-inWrite
	got := make(chan struct{})
	go func() { e.Snapshot(); close(got) }()
	select {
	case <-got:
	case <-time.After(2 * time.Second):
		t.Error("the snapshot waited for the settings write")
	}
	close(release)
	if err := <-saved; err != nil {
		t.Fatal(err)
	}
	if e.SpeedUnit() != SpeedBits || savedSettings(t, e).SpeedUnit != SpeedBits {
		t.Errorf("the save did not reach memory and the file")
	}
}

// A colour assigned in memory while a commit writes its file must survive the
// commit, in memory and on disk.
func TestAChangeInMemoryDuringASaveIsKept(t *testing.T) {
	e, err := open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	e.beforeSave = sync.OnceValue(func() error {
		e.mu.Lock()
		c := 3
		e.settings.Interfaces["eth-new"] = &IfaceSettings{Name: "Ethernet 9", Color: &c}
		e.settingsTouchedLocked()
		e.mu.Unlock()
		return nil
	})
	if _, err := e.applySettings(func(s *Settings) { s.SpeedUnit = SpeedBits }); err != nil {
		t.Fatal(err)
	}
	for name, s := range map[string]Settings{"memory": e.settings.clone(), "file": savedSettings(t, e)} {
		if is := s.Interfaces["eth-new"]; is == nil || is.Color == nil || *is.Color != 3 || s.SpeedUnit != SpeedBits {
			t.Errorf("%s lost a change: interface %+v, speed unit %q", name, is, s.SpeedUnit)
		}
	}
	if e.settingsDirty.Load() {
		t.Error("still dirty after a save that holds everything")
	}
}

// A change made in memory alone is saved by the flush; a failing disk keeps it
// dirty, retried, with one notice after three failures in a row.
func TestUnsavedSettingsAreRetriedAndAFailingDiskIsReported(t *testing.T) {
	var said []string
	was := notify
	notify = func(title, _ string, _ func()) { said = append(said, title) }
	defer func() { notify = was }()
	e, err := open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	e.beforeSave = func() error { return errors.New("disk full") }
	e.mu.Lock()
	e.settings.Interfaces["eth-new"] = &IfaceSettings{Name: "Ethernet 9"}
	e.settingsTouchedLocked()
	e.mu.Unlock()
	for range 4 {
		e.flushSettings()
	}
	if !e.settingsDirty.Load() {
		t.Fatal("a failed save cleared the dirty mark")
	}
	if len(said) != 1 || said[0] != "Settings not saved" {
		t.Errorf("notices %q, want one after the third failure", said)
	}
	e.beforeSave = nil
	e.flushSettings()
	if e.settingsDirty.Load() || savedSettings(t, e).Interfaces["eth-new"] == nil {
		t.Error("the flush after the disk came back did not save")
	}
}

// A commit that wrote once, saw memory move, and then failed to write again
// leaves a file memory never took: it is marked for the tick to write back.
func TestAFailedRetryOfASaveMarksTheFileForRewriting(t *testing.T) {
	e, err := open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	calls := 0
	e.beforeSave = func() error {
		if calls++; calls == 1 {
			e.mu.Lock()
			e.settingsTouchedLocked()
			e.mu.Unlock()
			e.settingsDirty.Store(false) // as if the flush had saved it: only the failed retry may set it now
			return nil
		}
		return errors.New("disk full")
	}
	if _, err := e.applySettings(func(s *Settings) { s.SpeedUnit = SpeedBits }); err == nil {
		t.Fatal("the save did not fail")
	}
	if e.SpeedUnit() == SpeedBits || !e.settingsDirty.Load() {
		t.Errorf("memory took the failed change (%v) or the file was not marked (%v)", e.SpeedUnit(), e.settingsDirty.Load())
	}
}

// A colour assigned since the last flush is saved by Shutdown: no tick comes.
func TestShutdownSavesUnsavedSettings(t *testing.T) {
	e, err := open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	e.settings.Interfaces["eth-new"] = &IfaceSettings{Name: "Ethernet 9"}
	e.settingsTouchedLocked()
	e.mu.Unlock()
	e.Shutdown()
	if savedSettings(t, e).Interfaces["eth-new"] == nil {
		t.Error("Shutdown left the change unsaved")
	}
}

// A settings call that waited for settingsMu behind Shutdown's save must not
// write after it: a new engine may already have read the file.
func TestNoSettingsAreWrittenAfterShutdown(t *testing.T) {
	e, err := open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	e.Shutdown()
	e.settingsMu.Lock()
	_, err = e.saveCommit(func(s *Settings) { s.Interfaces["eth-late"] = &IfaceSettings{Name: "Ethernet 9"} })
	e.settingsMu.Unlock()
	if err == nil || savedSettings(t, e).Interfaces["eth-late"] != nil {
		t.Errorf("a commit after Shutdown wrote the file (err %v)", err)
	}
}
