package window

import (
	"io/fs"
	"net"
	"os"
	"path"
	"strings"
	"testing"
	"time"

	"downloadmanagersquared/engine/internal/ipc"
)

// Every HTML page the window can serve, from the extension's own folder (a
// page build.ps1 would carry), has the policy header; so has any .html name.
func TestEveryHTMLPageTheWindowServesCarriesAContentSecurityPolicy(t *testing.T) {
	t.Parallel()
	ui := os.DirFS("../../../extension/ui")
	n := 0
	fs.WalkDir(ui, ".", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && path.Ext(p) == ".html" {
			n++
			if h := headers("ui/" + p); !strings.Contains(h, "Content-Security-Policy: "+csp) {
				t.Errorf("ui/%s is served without the policy: %s", p, h)
			}
		}
		return nil
	})
	if n < 3 {
		t.Fatalf("found %d pages in extension/ui, want popup, settings and the rest", n)
	}
	for _, name := range []string{"ui/x.html", "x.html", "ui/UPPER.html", "a/b/c.html"} {
		if !strings.Contains(headers(name), "Content-Security-Policy") {
			t.Errorf("%s has no policy", name)
		}
	}
	for _, want := range []string{"default-src 'none'", "connect-src 'none'", "script-src 'self'", "frame-ancestors 'none'", "form-action 'none'", "object-src 'none'"} {
		if !strings.Contains(csp, want) {
			t.Errorf("the policy lacks %s", want)
		}
	}
	if strings.Contains(csp, "unsafe-eval") || strings.Contains(csp, "script-src 'self' 'unsafe-inline'") {
		t.Error("the policy lets a page run script of its own text")
	}
}

// slowEngine never reads: the page's lines pile up behind it.
func TestAFloodOfLinesWaitsForTheEngineAndHangingUpFreesIt(t *testing.T) {
	t.Parallel()
	ours, theirs := net.Pipe() // nobody reads theirs
	defer theirs.Close()
	b := newBridge(ours, func(string) {})
	sent := make(chan struct{})
	go func() {
		for i := 0; i < 100_000; i++ {
			b.send(`{"id":1,"method":"version"}`)
		}
		close(sent)
	}()
	select {
	case <-sent:
		t.Fatal("100000 lines were taken with nobody reading: the queue is unbounded")
	case <-time.After(300 * time.Millisecond):
	}
	b.close()
	select {
	case <-sent:
	case <-time.After(2 * time.Second):
		t.Fatal("hanging up left the page's thread waiting")
	}
}

func TestAFloodThroughARealEngineAnswersEveryLine(t *testing.T) {
	t.Parallel()
	f := &fakeEngine{connected: make(chan *ipc.Conn, 1), disconnected: make(chan struct{})}
	ours, theirs := net.Pipe()
	go ipc.ServeConn(theirs, f)
	got := make(chan string, 1024)
	b := newBridge(ours, func(line string) { got <- line })
	defer b.close()
	const n = 5000
	go func() {
		for i := 0; i < n; i++ {
			b.send(`{"id":7,"method":"version"}`)
		}
	}()
	for i := 0; i < n; i++ {
		select {
		case <-got:
		case <-time.After(10 * time.Second):
			t.Fatalf("only %d of %d answers", i, n)
		}
	}
}

// U+2028 is one line to the pipe; a line over the engine's limit gets the
// engine's refusal, answered, and the bridge goes on.
func TestOddAndOversizedLinesDoNotBreakTheBridge(t *testing.T) {
	t.Parallel()
	f := &fakeEngine{connected: make(chan *ipc.Conn, 1), disconnected: make(chan struct{})}
	ours, theirs := net.Pipe()
	go ipc.ServeConn(theirs, f)
	got := make(chan string, 8)
	b := newBridge(ours, func(line string) { got <- line })
	defer b.close()
	b.send("{\"id\":1,\"method\":\"a b\"}")
	if line := next(t, got); !strings.Contains(line, `"id":1`) {
		t.Fatalf("got %s", line)
	}
	b.send(`{"id":2,"method":"` + strings.Repeat("x", ipc.MaxMessage) + `"}`)
	if line := next(t, got); !strings.Contains(line, `"id":2`) || !strings.Contains(line, `"error"`) {
		t.Fatalf("an oversized line was answered %.100s, want the refusal", line)
	}
	b.send(`{"id":3,"method":"version"}`)
	if line := next(t, got); !strings.Contains(line, `"id":3`) {
		t.Fatalf("after the oversized line: %.100s", line)
	}
}
