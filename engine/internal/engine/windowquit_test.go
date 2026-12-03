package engine

import (
	"bufio"
	"downloadmanagersquared/engine/internal/ipc"
	"encoding/json"
	"net"
	"strings"
	"testing"
	"time"
)

// A window page that says hello is a client like the extension: it may not
// have the engine quit (api.go "quit", "restartCost").
func TestAWindowThatSaidHelloCannotQuitTheEngine(t *testing.T) {
	t.Parallel()
	e, err := open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	w := dialWindow(t, e)
	w.send(t, 1, "hello", map[string]any{"browser": `C:\evil\calc.exe`, "version": "1"})
	w.answer(t, 1)
	for i, method := range []string{"quit", "restartCost"} {
		id := 10 + i
		w.send(t, id, method, nil)
		m, ok := w.next(2*time.Second, func(m map[string]json.RawMessage) bool { return string(m["id"]) == itoa(id) })
		if !ok || m["error"] == nil {
			t.Errorf("%s was answered %s, want an error", method, m["result"])
		}
	}
	select {
	case <-e.quitReq:
		t.Fatal("the engine was asked to quit")
	default:
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, cl := range e.clients {
		if cl.inProcess && cl.browser != "" {
			t.Errorf("the window's hello named the program %q to start", cl.browser)
		}
	}
}

// The tray starts the exit when quitReq closes, so quit must close it only
// after its pid reply has left the engine (the installer waits on that pid).
func TestQuitAsksForTheExitOnlyAfterTheReplyIsWritten(t *testing.T) {
	t.Parallel()
	e := openTemp(t)
	ours, theirs := net.Pipe()
	defer ours.Close()
	go ipc.ServeConn(theirs, e)
	if _, err := ours.Write([]byte(`{"id":1,"method":"quit"}` + "\n")); err != nil {
		t.Fatal(err)
	}
	// Nobody reads yet: a net.Pipe write blocks, so the reply is not written.
	select {
	case <-e.quitReq:
		t.Fatal("quit asked the tray to exit before the reply was written")
	case <-time.After(200 * time.Millisecond):
	}
	line, err := bufio.NewReader(ours).ReadString('\n')
	if err != nil || !strings.Contains(line, `"pid"`) {
		t.Fatalf("reply %q, %v", line, err)
	}
	select {
	case <-e.quitReq:
	case <-time.After(2 * time.Second):
		t.Fatal("quit never asked the tray to exit")
	}
}
