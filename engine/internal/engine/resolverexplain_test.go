package engine

import (
	"strings"
	"sync"
	"testing"
	"time"
)

// The first resolve says once why browser windows open; later ones, and the
// next start, say nothing.
func TestTheFirstResolveExplainsTheWindowsOnce(t *testing.T) {
	var mu sync.Mutex
	var said []string
	was := notify
	notify = func(title, msg string, _ func()) { mu.Lock(); said = append(said, msg); mu.Unlock() }
	defer func() { notify = was }()
	dir := t.TempDir()
	e, err := open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	e.RequestResolve("d1", "eth", "https://files.example/get", "")
	e.RequestResolve("d2", "eth", "https://files.example/get", "")
	deadline := time.Now().Add(2 * time.Second)
	for !savedSettings(t, e).ResolverExplained && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond) // a second notice, if any, has had its chance
	mu.Lock()
	if len(said) != 1 || !strings.Contains(said[0], "files.example") {
		t.Errorf("notices %q, want one naming the site", said)
	}
	mu.Unlock()
	e.Shutdown()

	e, err = open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	e.RequestResolve("d3", "eth", "https://files.example/get", "")
	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if len(said) != 1 {
		t.Errorf("explained again after a restart: %q", said)
	}
}
