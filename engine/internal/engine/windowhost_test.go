package engine

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestWithoutWebView2AndNoExtensionTheBrowserStartsAndSaysWhereTheDownloadsAre(t *testing.T) {
	w := &fakeWindow{err: errors.New("WebView2 could not start")}
	e := openWithWindow(t, w)
	started := browsersStarted(t)
	shown := balloons(t)

	e.OpenWindow("")
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("no browser was started")
	}
	if len(*shown) != 1 || !strings.Contains((*shown)[0], "toolbar") {
		t.Fatalf("the notice was %q, want the one that says where the downloads are", *shown)
	}
}

func TestWithoutWebView2NoExtensionAndNoBrowserSaysWhatToInstall(t *testing.T) {
	w := &fakeWindow{err: errors.New("WebView2 could not start")}
	e := openWithWindow(t, w)
	old := startBrowser
	startBrowser = func(exe, url string) error { return errors.New("no browser") }
	t.Cleanup(func() { startBrowser = old })
	shown := balloons(t)

	e.OpenWindow("")
	if len(*shown) != 1 || !strings.Contains((*shown)[0], "WebView2 Runtime") {
		t.Fatalf("the notice was %q, want the one that says what to install", *shown)
	}
}
