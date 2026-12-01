package engine

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// openTemp is an engine in a folder of its own, shut down with the test.
func openTemp(t *testing.T) *Engine {
	t.Helper()
	e, err := open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.Shutdown)
	return e
}

// interactive are the methods that open a dialog, a window, a UAC prompt or the network or
// change the machine, which a test must not run for real. The loop below checks each is a method.
var interactive = []string{
	"quit", "installUpdate", "checkUpdate", "keepAllConnections", "setAutostart", "openLog", "openDataFolder",
	"pickFolder", "pickSaveFolder", "pickDir", "browseFolder", "addFromFiles", "openManager",
	"checkLines", "piaRegions", "setPia", "clearPia", "importTunnel", "showInFolder",
}

// Every method of the table, called with params that are not what it expects: an
// error or an answer, never a panic (the ipc layer would turn a panic into an error reply, so
// this calls the table directly), and the engine still answers ping-like calls afterwards.
func TestEveryMethodSurvivesGarbageParams(t *testing.T) {
	t.Parallel()
	e := openTemp(t)
	for _, m := range interactive {
		if _, ok := methods[m]; !ok {
			t.Errorf("interactive lists %q, which is not a method", m)
		}
	}
	params := []string{``, `null`, `"x"`, `[]`, `{"id":-1}`, `1000000000`, `-1`, `{}`, `{"id":"nope","iface":"nope","on":true,"into":"x"}`, `{"id":1e9}`}
	for name := range methods {
		if slices.Contains(interactive, name) {
			continue
		}
		for _, p := range params {
			done := make(chan any, 1)
			go func() {
				defer func() { done <- recover() }()
				e.Call(nil, name, []byte(p))
			}()
			select {
			case r := <-done:
				if r != nil {
					t.Errorf("%s with %s panicked: %v", name, p, r)
				}
			case <-time.After(10 * time.Second):
				t.Errorf("%s with %s did not return", name, p)
			}
		}
	}
	if res, err := e.Call(nil, "version", nil); err != nil || res != Version {
		t.Fatalf("version after the garbage: %v, %v", res, err)
	}
	if _, err := e.Call(nil, "getState", nil); err != nil {
		t.Fatal(err)
	}
}

func TestQuitAndRestartCostAreRefusedToTheExtension(t *testing.T) {
	t.Parallel()
	e := openTemp(t)
	x := connectExtension(t, e, fakeBrowserExe(t, "firefox.exe"), "UA")
	for _, m := range []string{"quit", "restartCost"} {
		if _, err := e.Call(x.conn, m, nil); err != errNotForExtension {
			t.Errorf("%s after hello: %v, want errNotForExtension", m, err)
		}
	}
	select {
	case <-e.quitReq:
		t.Fatal("quit from the extension asked the engine to quit")
	default:
	}
	// A client that has not said hello is the installer or the tray: it may (pinned).
	if _, err := e.Call(nil, "restartCost", nil); err != nil {
		t.Fatalf("restartCost from the installer: %v", err)
	}
}

// Arguments that are out of range or huge are refused or bounded, and finish at once.
func TestOutOfRangeArgumentsAreBounded(t *testing.T) {
	t.Parallel()
	e := openTemp(t)
	ids := make([]string, 100000)
	for i := range ids {
		ids[i] = fmt.Sprint(i)
	}
	big := strings.Repeat("x", 1<<20)
	for _, c := range []struct{ method, params string }{
		{"setForwardedPort", `{"iface":"eth","port":70000}`},
		{"setForwardedPort", `{"iface":"eth","port":-5}`},
		{"stepBacks", `{"stepBacks":{"a.example":4611686018427387904},"set":true}`},
		{"removeMany", `{"ids":["` + strings.Join(ids, `","`) + `"]}`},
		{"setInterface", `{"id":"` + big + `","enabled":true}`},
	} {
		start := time.Now()
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("%s panicked: %v", c.method, r)
				}
			}()
			e.Call(nil, c.method, []byte(c.params))
		}()
		if d := time.Since(start); d > time.Second {
			t.Errorf("%s took %s", c.method, d)
		}
	}
}
