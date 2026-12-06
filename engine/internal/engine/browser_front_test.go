package engine

import (
	"net"
	"testing"

	"downloadmanagersquared/engine/internal/ipc"
)

func TestFrontBrowserWindowRequiresHelloAndLimitsRepeatCalls(t *testing.T) {
	server, peer := net.Pipe()
	c := ipc.NewConn(server)
	defer c.Close()
	defer peer.Close()
	e := &Engine{clients: make(map[*ipc.Conn]*client)}
	const exe = `C:\browser\firefox.exe`
	calls := 0
	front := func(conn *ipc.Conn, browser string, pid uint32) error {
		calls++
		if conn != c || browser != exe || pid != 123 {
			t.Fatalf("front called with the wrong identity: %v, %q, %d", conn, browser, pid)
		}
		return nil
	}
	for _, cl := range []*client{
		nil,
		{browser: exe, browserPID: 123},
		{extension: true, inProcess: true, browser: exe, browserPID: 123},
		{extension: true, browser: exe},
		{extension: true, browserPID: 123},
	} {
		e.clients[c] = cl
		if err := e.frontBrowserWindow(c, nil, front); err != errBrowserIdentity {
			t.Fatalf("client %+v returned %v", cl, err)
		}
	}
	e.clients[c] = &client{extension: true, browser: exe, browserPID: 123}
	if err := e.frontBrowserWindow(c, []byte(`{"pid":456}`), front); err == nil {
		t.Fatal("accepted a process ID as a method parameter")
	}
	if calls != 0 {
		t.Fatalf("invalid requests reached foreground code %d times", calls)
	}
	// A hello on its own cannot authenticate the connection.
	if res, err := methods["frontBrowserWindow"](e, c, []byte(`{}`)); res != nil || err != errBrowserIdentity {
		t.Fatalf("a forged hello on an in-memory pipe returned %v, %v", res, err)
	}
	e.clients[c] = &client{extension: true, browser: exe, browserPID: 123}
	for range 2 {
		if err := e.frontBrowserWindow(c, []byte(`{}`), front); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 1 {
		t.Fatalf("foreground called %d times, want 1", calls)
	}
}
