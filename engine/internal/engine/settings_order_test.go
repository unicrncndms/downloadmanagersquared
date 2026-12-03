package engine

import (
	"bufio"
	"encoding/json"
	"net"
	"sync"
	"testing"
	"time"

	"downloadmanagersquared/engine/internal/download"
	"downloadmanagersquared/engine/internal/ipc"
	"downloadmanagersquared/engine/internal/paths"
)

// Two saves overlap, the first held after it committed: what the transfers
// use and the last settings published must still be the second save's.
func TestOverlappingSettingsSavesPropagateAndPublishInCommitOrder(t *testing.T) {
	e, err := open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	d := download.New(e, download.State{
		ID: "d1", URL: "https://x.test/f.bin", Dir: t.TempDir(), Filename: "f.bin",
		Size: 1 << 20, Probed: true, Status: download.StatusPaused, Added: time.Now(),
	})
	e.queue.Add(d)

	ours, theirs := net.Pipe()
	t.Cleanup(func() { ours.Close(); theirs.Close() })
	var mu sync.Mutex
	var last paths.Mode
	go func() {
		r := bufio.NewReader(theirs)
		for {
			line, err := r.ReadBytes('\n')
			if err != nil {
				return
			}
			var ev struct {
				Event string
				Data  struct {
					VPNHTTP paths.Mode `json:"vpnHttp"`
				}
			}
			if json.Unmarshal(line, &ev) == nil && ev.Event == "settings" {
				mu.Lock()
				last = ev.Data.VPNHTTP
				mu.Unlock()
			}
		}
	}()
	e.Connected(ipc.NewConn(ours))

	held, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	e.afterCommit = func() {
		once.Do(func() { close(held); <-release })
	}
	first, second := string(paths.Alongside), string(paths.VPNOnly)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); e.setSettings(settingsPatch{VPNHTTP: &first}) }()
	<-held
	go func() { defer wg.Done(); e.setSettings(settingsPatch{VPNHTTP: &second}) }()
	time.Sleep(100 * time.Millisecond) // the second save runs now, or waits for the first
	close(release)
	wg.Wait()

	if got := d.VPN(); got != paths.Mode(second) {
		t.Errorf("the download ended with VPN mode %q, want the later save's %q", got, second)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		mu.Lock()
		got := last
		mu.Unlock()
		if got == paths.Mode(second) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the last settings published had VPN mode %q, want %q", got, second)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
