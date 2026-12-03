package engine

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"downloadmanagersquared/engine/internal/download"
	"downloadmanagersquared/engine/internal/torrent"
)

// With a file of that name already in the folder, the onExists setting
// decides: rename adds as before, skip adds nothing, overwrite and ask hold
// the download for an answer, and a replace is for that one file only.
func TestExistingFileFollowsTheSetting(t *testing.T) {
	t.Parallel()
	e, err := open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	e.settings.MaxParallel = 0
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.iso"), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	add := func() map[string]string {
		t.Helper()
		r, err := e.addAsking(AddRequest{URL: "https://example.com/a.iso", Dir: dir})
		if err != nil {
			t.Fatal(err)
		}
		return r.(map[string]string)
	}
	listed := func() int { return len(e.queue.List()) }

	if r := add(); r["id"] == "" || listed() != 1 {
		t.Fatalf("rename: %v", r)
	}
	e.settings.OnExists = OnExistsSkip
	if r := add(); r["skipped"] == "" || listed() != 1 {
		t.Fatalf("skip: %v", r)
	}
	e.settings.OnExists = OnExistsOverwrite
	r := add()
	ask := r["ask"]
	if ask == "" || listed() != 1 {
		t.Fatalf("overwrite should hold: %v", r)
	}
	if _, err := e.answerAsk(ask, "keepboth"); err == nil {
		t.Fatal("an answer it did not offer was taken")
	}
	if _, err := e.answerAsk(ask, "replace"); err != nil || listed() != 2 {
		t.Fatalf("replace: %v, listed %d", err, listed())
	}
	var replacing int
	for _, en := range e.queue.List() {
		if s := en.Summary(); s.Filename == "a.iso" {
			replacing++
		}
	}
	if replacing != 1 {
		t.Fatalf("%d downloads are to replace a.iso, want 1", replacing)
	}
	if _, err := e.answerAsk(ask, "replace"); err == nil {
		t.Fatal("answered twice")
	}
	e.settings.OnExists = OnExistsAsk
	ask = add()["ask"]
	if _, err := e.answerAsk(ask, "cancel"); err != nil || listed() != 2 {
		t.Fatalf("cancel added it: %v", err)
	}
	ask = add()["ask"]
	if _, err := e.answerAsk(ask, "rename"); err != nil || listed() != 3 {
		t.Fatalf("keep both: %v", err)
	}
}

// A torrent's question about its file already there is one of the held ones,
// with Check and use it; the answer goes to the torrent, which queues again.
func TestTorrentAskIsAnsweredOnTheTorrent(t *testing.T) {
	t.Parallel()
	e, err := open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	e.settings.MaxParallel = 0
	id := queuedTorrent(t, e, 9)
	j, _ := e.queue.Get(id)
	tor := j.(*torrent.Torrent)
	tor.Stop(download.StatusPaused)
	for _, overwrite := range []bool{false, true} {
		e.askTorrent(tor, `"t9" is already in x.`, overwrite)
	}
	e.mu.Lock()
	asks := e.asksLocked()
	e.mu.Unlock()
	if len(asks) != 1 || asks[0].Existing != id || !slices.Contains(asks[0].Choices, AskChoice{"check", "Check and use it"}) {
		t.Fatalf("asks = %+v, want one, the warning, with Check and use it", asks)
	}
	if _, err := e.answerAsk(asks[0].ID, "check"); err != nil {
		t.Fatal(err)
	}
	if st := tor.State(); st.Exists != torrent.ExistsCheck || st.Status == download.StatusPaused {
		t.Fatalf("after the answer: exists %q, status %s", st.Exists, st.Status)
	}
}
