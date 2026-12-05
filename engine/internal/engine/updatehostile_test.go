package engine

import (
	"net/http"
	"testing"
	"time"
)

// installUpdate called while one is running is refused, and does not start a
// second download.
func TestInstallUpdateTwiceIsRefused(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	selecting := make(chan struct{}, 2)
	u := newUpdateState(t.TempDir(), "0.8.0", "", func() *http.Client {
		selecting <- struct{}{}
		<-release
		return nil
	}, func() {})
	if err := u.installUpdate(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-selecting:
	case <-time.After(5 * time.Second):
		t.Fatal("the install didn't start")
	}
	if err := u.installUpdate(); err == nil {
		t.Error("a second install was accepted while one runs")
	}
}

// A development build never asks GitHub and never installs.
func TestADevelopmentBuildNeitherChecksNorInstalls(t *testing.T) {
	u := newUpdateState(t.TempDir(), "dev", "", func() *http.Client {
		t.Error("a development build selected a client")
		return nil
	}, func() {})
	if err := u.installUpdate(); err == nil {
		t.Error("a development build installed an update")
	}
	u.checkUpdate(time.Now())
}
