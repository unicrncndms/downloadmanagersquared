package download

import (
	"bytes"
	"os"
	"path/filepath"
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
