package download

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// Ticket 14: removing a queued download that shares a filename must not
// delete the partial file of another download.
func TestReview14QueuedDiscardKeepsOthersPart(t *testing.T) {
	data := randomData(24 << 20)
	srv := fileServer(t, data, nil)
	dir := t.TempDir()
	env := &testEnv{ifaces: []Iface{iface("any", 3, 3*time.Millisecond)}, main: "any", finished: make(chan struct{})}
	first := New(env, State{ID: "r14a", URL: srv.URL + "/file/any", Dir: dir, Size: -1})
	first.Start()
	for first.Summary().Done < 2<<20 {
		time.Sleep(20 * time.Millisecond)
	}
	first.Stop(StatusPaused)
	st := first.State()
	part := filepath.Join(dir, st.Filename+partSuffix)
	before, err := os.ReadFile(part)
	if err != nil {
		t.Fatal(err)
	}
	second := New(env, State{ID: "r14b", URL: srv.URL + "/file/any", Dir: dir, Filename: st.Filename, Size: -1, Status: StatusQueued})
	second.Discard(true)
	after, err := os.ReadFile(part)
	if err != nil {
		t.Fatalf("the first download's partial file is gone: %v", err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("the first download's partial file changed")
	}
}

// Ticket 16: a server that ignores Range and serves a longer file on the full
// GET than the probe reported must not leave a truncated file marked complete.
func TestReview16NonRangeLongerBodyNotTruncated(t *testing.T) {
	short := randomData(2 << 20)
	long := append(append([]byte{}, short...), randomData(1<<20)...)
	var n atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := long
		if n.Add(1) == 1 {
			body = short // the probe
		}
		w.Header().Set("Content-Length", fmt.Sprint(len(body)))
		w.Write(body) // ignores Range
	}))
	defer srv.Close()
	dir := t.TempDir()
	env := &testEnv{ifaces: []Iface{iface("any", 1, 0)}, main: "any", finished: make(chan struct{})}
	d := New(env, State{ID: "r16", URL: srv.URL + "/thing.bin", Dir: dir, Size: -1})
	d.Start()
	select {
	case <-env.finished:
	case <-time.After(15 * time.Second):
		return // not completed: not marked complete with a wrong file
	}
	s := d.Summary()
	if s.Status != StatusCompleted {
		return
	}
	got, err := os.ReadFile(filepath.Join(s.Dir, s.Filename))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, long) {
		t.Fatalf("marked complete with %d bytes, the server serves %d", len(got), len(long))
	}
}

// Ticket 17: SetDir of a paused regular download across drives must not panic.
func TestReview17SetDirAcrossDrivesRegularDownload(t *testing.T) {
	otherDrive(t)
	data := randomData(24 << 20)
	srv := fileServer(t, data, nil)
	dir, target := t.TempDir(), t.TempDir()
	env := &testEnv{ifaces: []Iface{iface("any", 3, 3*time.Millisecond)}, main: "any", finished: make(chan struct{})}
	d := New(env, State{ID: "r17", URL: srv.URL + "/file/any", Dir: dir, Size: -1})
	d.Start()
	for d.Summary().Done < 2<<20 {
		time.Sleep(20 * time.Millisecond)
	}
	d.Stop(StatusPaused)
	if !d.State().Allocated {
		t.Fatal("no partial file")
	}
	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Fatalf("SetDir panicked: %v", r)
			}
		}()
		if err := d.SetDir(target); err != nil {
			t.Fatal(err)
		}
	}()
	if _, err := os.Stat(filepath.Join(target, d.State().Filename+partSuffix)); err != nil {
		t.Fatalf("partial file not in the new folder: %v", err)
	}
}

// Ticket 19: mirrors without a common checksum must not mix their bytes.
func TestReview19MirrorsWithoutChecksumDontMix(t *testing.T) {
	data := randomData(16 << 20)
	old := bytes.Clone(data)
	for i := 0; i < len(old); i += 4096 {
		old[i] ^= 0xff // same size, another version
	}
	a, _ := mirror(t, data, t0, nil)
	b, _ := mirror(t, old, t0, nil)
	env := &testEnv{ifaces: []Iface{iface("eth", 1, 40*time.Millisecond), iface("wifi", 2, 5*time.Millisecond)}, main: "eth"}
	d := runToEnd(t, env, State{
		ID: "r19", URL: a.URL + "/big.iso", Dir: t.TempDir(), Filename: "big.iso", Size: -1,
		Mirrors:  []Mirror{{URL: a.URL + "/big.iso"}, {URL: b.URL + "/big.iso"}},
		MetaSize: int64(len(data)),
	})
	s := d.Summary()
	if s.Status != StatusCompleted {
		return
	}
	got, err := os.ReadFile(filepath.Join(s.Dir, s.Filename))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, data) && !bytes.Equal(got, old) {
		t.Fatal("marked complete with bytes of both versions")
	}
}

// Ticket 22: moving a fetched part's folder must not replace a partial file
// already in the new folder.
func TestReview22SetFolderIntoKeepsOccupiedPart(t *testing.T) {
	_, srv := serveParts(t, "split-solid.7z")
	into, moved := t.TempDir(), t.TempDir()
	env := &setEnv{testEnv: testEnv{ifaces: []Iface{iface("eth", 2, 0)}, main: "eth"}}
	p3 := part(env, srv, 3, into)
	p3.Start()
	waitUntil(t, "part 3 completed", completed(p3))
	name := p3.State().Filename
	occupied := filepath.Join(moved, name+partSuffix)
	if err := os.WriteFile(occupied, []byte("another download's bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := p3.SetFolderInto(moved); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(occupied)
	if err != nil || string(got) != "another download's bytes" {
		t.Fatalf("the other partial file was replaced: %d bytes, %v", len(got), err)
	}
}

// Ticket 23: Hold right after Start must not panic.
func TestReview23HoldRightAfterStart(t *testing.T) {
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("Hold panicked: %v", r)
		}
	}()
	for range 3000 {
		s := NewSet("k", "big.7z")
		s.Start()
		s.Hold()()
		s.Stop()
	}
}
