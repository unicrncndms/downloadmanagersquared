package engine

import (
	"bufio"
	"encoding/json"
	"net"
	"slices"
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
	first := testSettingsPatch(t, `{"vpnHttp":"alongside"}`)
	second := testSettingsPatch(t, `{"vpnHttp":"vpn"}`)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); e.setSettings(first) }()
	<-held
	go func() { defer wg.Done(); e.setSettings(second) }()
	time.Sleep(100 * time.Millisecond) // the second save runs now, or waits for the first
	close(release)
	wg.Wait()

	if got := d.VPN(); got != paths.VPNOnly {
		t.Errorf("the download ended with VPN mode %q, want the later save's %q", got, paths.VPNOnly)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		mu.Lock()
		got := last
		mu.Unlock()
		if got == paths.VPNOnly {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the last settings published had VPN mode %q, want %q", got, paths.VPNOnly)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

type gatedHello struct {
	*Engine
	beforeReply func()
}

func (g gatedHello) Call(c *ipc.Conn, method string, params json.RawMessage) (any, error) {
	res, err := g.Engine.Call(c, method, params)
	if method != "hello" || err != nil {
		return res, err
	}
	g.beforeReply()
	after, ok := res.(ipc.AfterReply)
	if !ok {
		after.Result = res
	}
	return ipc.AfterReply{Result: after.Result, Then: func() {
		if after.Then != nil {
			after.Then()
		}
		// Mark the end of hello's messages so the client can check its final settings.
		c.Emit("helloDone", nil)
	}}, nil
}

func TestExtensionHelloKeepsTheNewestSettings(t *testing.T) {
	e := openTemp(t)
	firefox := fakeBrowserExe(t, "firefox.exe")
	connectExtension(t, e, firefox, "Firefox UA") // record the seen version before holding a save

	held, release := make(chan struct{}), make(chan struct{})
	releaseSave := sync.OnceFunc(func() { close(release) })
	e.afterCommit = sync.OnceFunc(func() { close(held); <-release })
	first := testSettingsPatch(t, `{"neverCapture":["first.example"]}`)
	var saveErr error
	saved := make(chan struct{})
	go func() {
		defer close(saved)
		_, saveErr = e.setSettings(first)
	}()
	defer func() { releaseSave(); <-saved }()
	select {
	case <-held:
	case <-time.After(2 * time.Second):
		t.Fatal("the first save did not reach the propagation gate")
	}

	ready, reply := make(chan struct{}), make(chan struct{})
	releaseReply := sync.OnceFunc(func() { close(reply) })
	defer releaseReply()
	client, server := net.Pipe()
	defer client.Close()
	go ipc.ServeConn(server, gatedHello{Engine: e, beforeReply: func() { close(ready); <-reply }})
	client.SetWriteDeadline(time.Now().Add(2 * time.Second))
	params, _ := json.Marshal(helloParams{Browser: firefox, UserAgent: "Firefox UA"})
	if err := json.NewEncoder(client).Encode(ipc.Request{ID: 1, Method: "hello", Params: params}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ready:
	case <-time.After(2 * time.Second):
		t.Fatal("hello did not take its snapshot while the save was held")
	}

	// Let a second save broadcast newer settings before IPC can queue the reply.
	releaseSave()
	<-saved
	if saveErr != nil {
		t.Fatal(saveErr)
	}
	want := []string{"first.example", "never.example"}
	if _, err := e.setSettings(testSettingsPatch(t, `{"neverCapture":["first.example","never.example"]}`)); err != nil {
		t.Fatal(err)
	}

	client.SetReadDeadline(time.Now().Add(2 * time.Second))
	dec := json.NewDecoder(client)
	var last []string
	var answered bool
	read := func() string {
		var msg struct {
			ID     int
			Result hello
			Error  string
			Event  string
			Data   Settings
		}
		if err := dec.Decode(&msg); err != nil {
			t.Fatalf("reading extension messages: %v", err)
		}
		if msg.ID == 1 {
			if msg.Error != "" {
				t.Fatal(msg.Error)
			}
			answered = true
			last = msg.Result.Settings.NeverCapture
		}
		if msg.Event == "settings" {
			last = msg.Data.NeverCapture
		}
		return msg.Event
	}
	for !slices.Equal(last, want) {
		read()
	}
	releaseReply()
	for read() != "helloDone" {
	}
	if !answered || !slices.Equal(last, want) {
		t.Fatalf("hello answered: %v, final Never Capture rules: %q, want %q", answered, last, want)
	}
}
