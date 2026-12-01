package engine

import (
	"encoding/json"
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
