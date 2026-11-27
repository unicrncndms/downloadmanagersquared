package engine

import (
	"testing"
	"time"
)

// installUpdate called while one is running is refused, and does not start a
// second download.
func TestInstallUpdateTwiceIsRefused(t *testing.T) {
	oldVersion := Version
	Version = "0.8.0"
	defer func() { Version = oldVersion }()
	e := loopbackEngine(t)
	e.mu.Lock()
	e.updInstall = true
	e.mu.Unlock()
	if err := e.installUpdate(); err == nil {
		t.Error("a second install was accepted while one runs")
	}
}

// A development build never asks GitHub and never installs.
func TestADevelopmentBuildNeitherChecksNorInstalls(t *testing.T) {
	oldVersion := Version
	Version = "dev"
	defer func() { Version = oldVersion }()
	e := loopbackEngine(t)
	if err := e.installUpdate(); err == nil {
		t.Error("a development build installed an update")
	}
	e.checkUpdate(time.Now())
	if e.updChecking {
		t.Error("a development build checked for an update")
	}
}
