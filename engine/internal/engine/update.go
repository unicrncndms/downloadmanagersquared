// This file owns update checks, notices and background installs. Call into it
// without Engine.mu. Neither callback runs with the update lock held, so client
// selection can take Engine.mu without nesting the locks.
package engine

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"downloadmanagersquared/engine/internal/install"
	"downloadmanagersquared/engine/internal/update"
	"downloadmanagersquared/engine/internal/winutil"
)

// UpdateView is a newer release than this engine, shown as a notice.
type UpdateView struct {
	Version    string `json:"version"`
	URL        string `json:"url"`
	Installing bool   `json:"installing,omitempty"` // the update is being downloaded
	Error      string `json:"error,omitempty"`      // why the last try failed
}

// updateAPI is GitHub's answer for the latest release (tests supply their own).
func updateAPI() string { return "https://api.github.com/repos/" + install.Repo + "/releases/latest" }

type updateState struct {
	file        string
	version     string
	apiURL      string
	client      func() *http.Client
	requestPush func()

	mu         sync.Mutex
	state      update.State // the last check for a newer release; under mu
	checking   bool         // a check is running; under mu
	installing bool         // an update is being downloaded; under mu
	installErr string       // why the last install failed; under mu
}

func newUpdateState(dir, version, apiURL string, client func() *http.Client, requestPush func()) *updateState {
	file := filepath.Join(dir, "update.json")
	return &updateState{file: file, version: version, apiURL: apiURL, client: client, requestPush: requestPush, state: update.Load(file)}
}

// checkUpdate asks GitHub for the latest release when a day has passed since
// the last time, in the background. A failure is logged and waits for the
// next day like a success. Development builds never ask.
func (u *updateState) checkUpdate(now time.Time) {
	if !update.Release(u.version) {
		return
	}
	u.mu.Lock()
	due := !u.checking && u.state.Due(now)
	u.mu.Unlock()
	if !due {
		return
	}
	client := u.client()
	if client == nil { // VPN only and no tunnel up: asked again on a later tick
		return
	}
	u.mu.Lock()
	// A manual check may have started or finished during path selection.
	if u.checking || !u.state.Due(now) {
		u.mu.Unlock()
		return
	}
	u.checking = true
	u.mu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		v, url, err := update.Fetch(ctx, client, u.apiURL)
		u.mu.Lock()
		defer u.mu.Unlock()
		u.checking = false
		u.state.Checked = now
		if err != nil {
			log.Printf("checking for an update: %v", err)
		} else {
			u.state.Latest, u.state.URL = v, url
		}
		if err := u.state.Save(u.file); err != nil {
			log.Printf("saving the update check: %v", err)
		}
	}()
}

func (u *updateState) view() *UpdateView {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.viewLocked()
}

// viewLocked is the notice for the state, or nil when this engine is
// the newest. Called with u.mu held.
func (u *updateState) viewLocked() *UpdateView {
	v, url, ok := u.state.Available(u.version)
	if !ok {
		return nil
	}
	return &UpdateView{Version: v, URL: url, Installing: u.installing, Error: u.installErr}
}

var errDevBuild = userErr("This is a development build, which does not check for updates.")

// checkUpdateNow asks GitHub now, whatever the last check was, and answers
// the notice (nil: this engine is the newest).
func (u *updateState) checkUpdateNow() (*UpdateView, error) {
	if !update.Release(u.version) {
		return nil, errDevBuild
	}
	client := u.client()
	u.mu.Lock()
	if u.checking {
		u.mu.Unlock()
		return nil, userErr("A check is already running. Try again in a moment.")
	}
	if client == nil {
		u.mu.Unlock()
		return nil, userErr("No connection to look for an update through.")
	}
	u.checking = true
	u.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	v, url, err := update.Fetch(ctx, client, u.apiURL)
	u.mu.Lock()
	u.checking = false
	if err != nil {
		u.mu.Unlock()
		log.Printf("checking for an update: %v", err)
		return nil, userErr("Could not reach GitHub to look for an update.")
	}
	u.state.Checked, u.state.Latest, u.state.URL = time.Now(), v, url
	if err := u.state.Save(u.file); err != nil {
		log.Printf("saving the update check: %v", err)
	}
	view := u.viewLocked()
	u.mu.Unlock()
	u.requestPush()
	return view, nil
}

// installUpdate downloads the latest release in the background and starts its
// engine, which upgrades this install by the normal path (it asks about
// restart cost and has this engine quit). Progress and failure show in the
// state's update notice.
func (u *updateState) installUpdate() error {
	if !update.Release(u.version) {
		return errDevBuild
	}
	u.mu.Lock()
	if u.installing {
		u.mu.Unlock()
		return userErr("An update is already being downloaded.")
	}
	u.installing, u.installErr = true, ""
	u.mu.Unlock()
	u.requestPush()
	go func() {
		err := u.downloadAndStart()
		u.mu.Lock()
		u.installing = false
		if err != nil {
			log.Printf("installing the update: %v", err)
			u.installErr = err.Error()
		}
		u.mu.Unlock()
		u.requestPush()
	}()
	return nil
}

func (u *updateState) downloadAndStart() error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	client := u.client()
	if client == nil {
		return userErr("No connection to find the update through.")
	}
	l, err := update.FetchLatest(ctx, client, u.apiURL)
	if err != nil {
		return userErr("Could not reach GitHub to find the update.")
	}
	if !update.Newer(l.Version, u.version) {
		return userErr("You already have the newest version.")
	}
	if l.ZipURL == "" {
		return userErr("The release has no engine download.")
	}
	if err := update.CheckSignature(ctx, client, l); err != nil {
		return err
	}
	exe, sum, err := update.Download(ctx, client, l.ZipURL, l.Digest)
	if err != nil {
		return err
	}
	// Held from the check to the start, so no same-user program can swap the exe in between.
	held, err := winutil.HoldUnchanged(exe)
	if err == nil {
		err = update.CheckExe(held, sum)
	}
	if err != nil {
		os.RemoveAll(filepath.Dir(exe))
		return userErr("The downloaded update could not be checked again, so it is not started: " + err.Error())
	}
	defer held.Close()
	if err := winutil.StartDetached(exe); err != nil {
		os.RemoveAll(filepath.Dir(exe))
		return userErr("Could not start the downloaded update: " + err.Error())
	}
	return nil
}

// userErr is an error whose sentence is shown to the user as is, so it
// starts with a capital.
func userErr(s string) error { return errors.New(s) }
