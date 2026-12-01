package engine

import (
	"fmt"
	mrand "math/rand/v2"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"downloadmanagersquared/engine/internal/download"
	"downloadmanagersquared/engine/internal/window"
)

// The real Downloads window says which window it is, so the picker opens over it.
var _ windowHandle = (*window.Window)(nil)

// Add's folder switch: true asks for the folder, false leaves it a file even
// with the default on, and leaving it out takes the default.
func TestAddCanSwitchDownloadAsFolderOnOrOff(t *testing.T) {
	t.Parallel()
	e, err := open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	folder := func(id string) *download.Folder {
		d, err := e.get(id)
		if err != nil {
			t.Fatal(err)
		}
		return d.State().Folder
	}
	yes, no := true, false
	on, _ := e.Add(AddRequest{URL: "https://example.com/a.zip", Folder: &yes})
	if f := folder(on); f == nil || !f.On || f.Into != "" {
		t.Fatalf("switched on when added: %+v, want on and waiting for the folder", f)
	}
	e.applySettings(func(s *Settings) { s.FolderDefault = true })
	off, _ := e.Add(AddRequest{URL: "https://example.com/b.zip", Folder: &no})
	if f := folder(off); f != nil {
		t.Fatalf("switched off when added, default on: %+v", f)
	}
}

// pickFolder shows the folder picker over the Downloads window and, when a
// folder is chosen, makes it the download's folder to extract into. It
// answers at once: the picker may stay open longer than a call may take.
func TestPickFolderSetsTheFolderToExtractInto(t *testing.T) {
	t.Parallel()
	e, err := open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	e.SetWindow(handleWindow(42))
	chosen := t.TempDir()
	type shown struct {
		owner        uintptr
		start, title string
	}
	got := make(chan shown, 2)
	var pick atomic.Value // the folder the picker answers with; "" cancels (read by the picker goroutine)
	pick.Store(chosen)
	e.pickFolder = func(owner uintptr, start, title string) (string, bool) {
		got <- shown{owner, start, title}
		p := pick.Load().(string)
		return p, p != ""
	}
	yes := true
	id, _ := e.Add(AddRequest{URL: "https://example.com/big.zip", Folder: &yes})
	e.mu.Lock()
	start := e.settings.SaveDir // each starts there, whatever was chosen before
	e.mu.Unlock()
	if _, err := e.Call(nil, "pickFolder", []byte(fmt.Sprintf(`{"id":%q}`, id))); err != nil {
		t.Fatal(err)
	}
	s := <-got
	if s.owner != 42 || s.start != start || s.title == "" {
		t.Fatalf("picker shown as %+v, want over the window, at the last folder %q", s, start)
	}
	waitFor(t, "the chosen folder", 5*time.Second, func() bool {
		d, _ := e.get(id)
		f := d.State().Folder
		e.mu.Lock()
		recent := e.settings.FolderDirs // set just after the download's folder
		e.mu.Unlock()
		return f != nil && f.Into == chosen && len(recent) > 0 && recent[0] == chosen
	})

	// Cancelled: nothing changes.
	pick.Store("")
	other, _ := e.Add(AddRequest{URL: "https://example.com/other.zip", Folder: &yes})
	if _, err := e.Call(nil, "pickFolder", []byte(fmt.Sprintf(`{"id":%q}`, other))); err != nil {
		t.Fatal(err)
	}
	<-got
	time.Sleep(50 * time.Millisecond)
	if d, _ := e.get(other); d.State().Folder.Into != "" {
		t.Fatalf("a cancelled picker set the folder: %+v", d.State().Folder)
	}
	if _, err := e.Call(nil, "pickFolder", []byte(`{"id":"nope"}`)); err == nil {
		t.Fatal("pickFolder took an unknown download")
	}
	// Again once it has a folder: a move, starting at that folder.
	moved := t.TempDir()
	pick.Store(moved)
	if _, err := e.Call(nil, "pickFolder", []byte(fmt.Sprintf(`{"id":%q}`, id))); err != nil {
		t.Fatal(err)
	}
	if s := <-got; s.start != chosen || !strings.Contains(s.title, "move") {
		t.Fatalf("picker for a move shown as %+v, want at %q", s, chosen)
	}
	waitFor(t, "the folder moved to", 5*time.Second, func() bool {
		d, _ := e.get(id)
		return d.State().Folder.Into == moved
	})
	// Not for a download that isn't a Download as folder.
	plain, _ := e.Add(AddRequest{URL: "https://example.com/plain.iso"})
	if _, err := e.Call(nil, "pickFolder", []byte(fmt.Sprintf(`{"id":%q}`, plain))); err == nil {
		t.Fatal("pickFolder took a download that isn't a folder")
	}
}

// A test's Downloads window counts as in front: the picker opens over it.
func init() { isForeground = func(uintptr) bool { return true } }

// handleWindow is a Downloads window that is open and in front, with this handle.
type handleWindow uintptr

func (handleWindow) Open(string) error { return nil }
func (w handleWindow) Handle() uintptr { return uintptr(w) }

// Each folder extracted into goes to the front of the recent folders, which
// the extension offers under Change… without opening the picker: five at
// most, each once whatever its case.
func TestRecentFoldersKeepTheLastFive(t *testing.T) {
	t.Parallel()
	var s Settings
	for _, d := range []string{`C:\a`, `D:\b`, `C:\A`, `E:\c`, `F:\d`, `G:\e`, `H:\f`} {
		s.useFolder(d)
	}
	want := []string{`H:\f`, `G:\e`, `F:\d`, `E:\c`, `C:\A`}
	if fmt.Sprint(s.FolderDirs) != fmt.Sprint(want) {
		t.Fatalf("recent %v", s.FolderDirs)
	}
}

// A new torrent port is one that can be bound: Windows reserves ranges
// (Hyper-V, dynamic port exclusions) where a listen is refused, and a port
// there would leave torrents with outgoing peers only for good.
func TestANewTorrentPortCanBeBound(t *testing.T) {
	t.Parallel()
	taken, err := net.Listen("tcp4", probeHost+":0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	busy := taken.Addr().(*net.TCPAddr).Port
	tries := []int{busy, busy, busy}
	pick := func() int {
		if len(tries) > 0 {
			p := tries[0]
			tries = tries[1:]
			return p
		}
		return 20000 + mrand.IntN(40000)
	}
	p := pickTorrentPort(pick)
	if p == busy || !bindable(p) {
		t.Fatalf("picked %d (busy %d)", p, busy)
	}
}
