// dms-host is the native-messaging shim the browser starts. It relays messages
// between the extension (length-prefixed JSON on stdio) and the engine (JSON
// lines on the named pipe), starting the engine if it isn't running.
package main

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/sys/windows"

	"downloadmanagersquared/engine/internal/ipc"
	"downloadmanagersquared/engine/internal/winutil"
)

func main() {
	winutil.RestrictDllSearch()
	// Started by hand (stdin is a console, not the browser's pipe): explain instead of relaying.
	var mode uint32
	if windows.GetConsoleMode(windows.Handle(os.Stdin.Fd()), &mode) == nil {
		os.Stdout.WriteString("dms-host.exe is the helper the browser starts to talk to the download engine.\n" +
			"There is no need to run it yourself. The engine is dms-engine.exe (it runs in the tray).\n")
		return
	}
	in := bufio.NewReader(os.Stdin)
	if err := writeFrame(os.Stdout, []byte(`{"event":"nativeHost","data":{"waitForEngine":true}}`)); err != nil {
		return
	}
	var conn net.Conn
	var err error
	if takeWaitRequest(in) {
		conn, err = waitForEngine(in, os.Stdout)
	} else {
		conn, err = connect()
	}
	if err != nil {
		writeFrame(os.Stdout, mustJSON(map[string]any{"event": "engineUnavailable", "data": err.Error()}))
		return
	}
	defer conn.Close()
	// The engine opens pages in the browser that started this host.
	var browser string
	var browserPID uint32
	if parent, err := winutil.OpenBrowserParent(windows.GetCurrentProcessId(), ""); err == nil {
		browser, browserPID = parent.Exe, parent.PID
		defer parent.Close()
	}

	// Both relays write to the browser: one write per frame, one writer at a time.
	out := &lockedWriter{w: os.Stdout}
	done := make(chan struct{}, 2)
	go func() { relayIn(in, conn, out, browser, browserPID); done <- struct{}{} }()
	go func() { relayOut(conn, out); done <- struct{}{} }()
	<-done
}

// A wait-only port starts with this control frame. Peek so every ordinary
// first message, even a malformed one, goes through the usual relay.
func takeWaitRequest(in *bufio.Reader) bool {
	const request = `{"waitForEngine":true}`
	header, err := in.Peek(4)
	if err != nil || binary.LittleEndian.Uint32(header) != uint32(len(request)) {
		return false
	}
	frame, err := in.Peek(4 + len(request))
	if err != nil || !bytes.Equal(frame[4:], []byte(request)) {
		return false
	}
	in.Discard(len(frame))
	return true
}

// Wait for someone else to start the engine. A native port keeps the extension
// worker alive during the wait. The browser sends hello only after engineReady;
// peeking for it also detects when the browser closes its side while we wait.
func waitForEngine(in *bufio.Reader, out io.Writer) (net.Conn, error) {
	input := make(chan error, 1)
	go func() {
		_, err := in.Peek(1)
		input <- err
	}()
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		c, err := dialEngine(time.Second)
		if err == nil {
			if err = writeFrame(out, []byte(`{"event":"engineReady"}`)); err == nil {
				err = <-input
			}
			if err == nil {
				return c, nil
			}
			c.Close()
			return nil, err
		}
		select {
		case <-input:
			return nil, io.EOF
		case <-tick.C:
		}
	}
}

// maxToBrowser is the largest message a browser takes from a native app (Firefox and Chrome alike); a
// longer one makes it drop the connection.
const maxToBrowser = 1 << 20

// relayIn passes the browser's messages to the engine as JSON lines, until either
// side closes. Messages that aren't JSON are skipped; one longer than the
// engine reads is answered to the browser (reply) with an error, if its id shows.
func relayIn(from io.Reader, to io.Writer, reply io.Writer, browser string, browserPID uint32) {
	for {
		msg, err := readFrame(from, ipc.MaxMessage-1) // -1: the newline
		if errors.Is(err, errTooLong) {
			if id := ipc.LineID(msg); id != nil {
				writeFrame(reply, ipc.TooLongReply(id))
			}
			continue
		}
		if err != nil {
			return
		}
		var buf bytes.Buffer
		if json.Compact(&buf, withBrowser(msg, browser, browserPID)) != nil {
			continue
		}
		if m := method(msg); m == "pickFolder" || m == "pickSaveFolder" || m == "pickDir" || m == "browseFolder" {
			// The engine runs in the background, so Windows would put its
			// folder picker behind the browser. The browser started this host and is
			// in front, so the host may let the engine come forward.
			allowForeground()
		}
		buf.WriteByte('\n')
		if _, err := to.Write(buf.Bytes()); err != nil {
			return
		}
	}
}

// maxLine is the longest engine line relayed at all, whole or in chunks; a
// variable so the test needn't build one that long.
var maxLine = 64 << 20

// chunkSize is the slice of a long line one chunk message carries. A JSON
// string at most doubles it (quotes, backslashes), so a message stays well
// under maxToBrowser.
const chunkSize = 256 << 10

// chunks splits a line that the browser would not take into messages
// {"chunk":i,"of":n,"id":id,"data":"..."} that the extension joins again
// (extension/lib/chunks.js). Cuts fall on rune boundaries, so each slice is
// valid in a JSON string.
func chunks(line []byte, id int) [][]byte {
	var parts [][]byte
	for len(line) > 0 {
		n := min(chunkSize, len(line))
		for n < len(line) && !utf8.RuneStart(line[n]) {
			n--
		}
		parts = append(parts, line[:n])
		line = line[n:]
	}
	out := make([][]byte, len(parts))
	for i, p := range parts {
		var b bytes.Buffer
		enc := json.NewEncoder(&b)
		enc.SetEscapeHTML(false)
		enc.Encode(map[string]any{"chunk": i, "of": len(parts), "id": id, "data": string(p)})
		out[i] = bytes.TrimSpace(b.Bytes())
	}
	return out
}

// relayOut passes the engine's lines to the browser as messages, until either side
// closes. A line over maxToBrowser goes in chunks (the lines that fit are sent
// as before, so an older extension loses nothing). One over maxLine is skipped
// rather than costing the connection, and the browser is told so: a state too long
// would otherwise leave the pages showing an old list with nothing to say why.
func relayOut(from io.Reader, to io.Writer) {
	r := bufio.NewReaderSize(from, 64<<10)
	sent := 0 // lines chunked so far: each one's id
	for {
		line, err := ipc.ReadLine(r, maxLine)
		if err == nil && len(bytes.TrimSpace(line)) > maxToBrowser {
			sent++
			for _, m := range chunks(bytes.TrimSpace(line), sent) {
				if writeFrame(to, m) != nil {
					return
				}
			}
			continue
		}
		if errors.Is(err, ipc.ErrTooLong) {
			if writeFrame(to, []byte(`{"event":"tooLong"}`)) != nil {
				return
			}
			continue
		}
		if err != nil {
			return
		}
		if err := writeFrame(to, bytes.TrimSpace(line)); err != nil {
			return
		}
	}
}

// allowForeground lets the engine bring its next window to the front; tests
// replace it.
var allowForeground = winutil.AllowForeground

// method is the request's method, "" if it has none.
func method(msg []byte) string {
	var req struct {
		Method string `json:"method"`
	}
	json.Unmarshal(msg, &req)
	return req.Method
}

// withBrowser adds the browser's exe and PID to the extension's hello. They
// come from the host, since the engine can start that exe and raise its window.
func withBrowser(msg []byte, exe string, pid uint32) []byte {
	var req struct {
		ID     json.RawMessage            `json:"id"`
		Method string                     `json:"method"`
		Params map[string]json.RawMessage `json:"params"`
	}
	if json.Unmarshal(msg, &req) != nil || req.Method != "hello" {
		return msg
	}
	changed := false
	for name := range req.Params {
		if strings.EqualFold(name, "browser") || strings.EqualFold(name, "browserPID") {
			delete(req.Params, name)
			changed = true
		}
	}
	if exe != "" {
		if req.Params == nil {
			req.Params = map[string]json.RawMessage{}
		}
		req.Params["browser"], _ = json.Marshal(exe)
		req.Params["browserPID"], _ = json.Marshal(pid)
	} else if !changed {
		return msg
	}
	b, err := json.Marshal(req)
	if err != nil {
		return msg
	}
	return b
}

// Seams for tests.
var (
	dialEngine  = ipc.Dial
	spawnEngine = startEngine
)

// busyWait bounds how long the host waits for an engine that owns the pipe but is not accepting yet.
const busyWait = 10 * time.Second

func connect() (net.Conn, error) {
	// A timeout means the pipe exists: a starting engine owns it. Wait for it, never start a second one.
	// Any other error (missing pipe, wrong owner) means no usable engine.
	for deadline := time.Now().Add(busyWait); ; time.Sleep(50 * time.Millisecond) {
		c, err := dialEngine(time.Second)
		if err == nil {
			return c, nil
		}
		var ne net.Error
		if !errors.As(err, &ne) || !ne.Timeout() {
			break
		}
		if time.Now().After(deadline) {
			return nil, err
		}
	}
	// An update or uninstall quit the engine: starting the old exe now would
	// lock it against the copy or the removal. An update starts the new
	// engine itself; after an uninstall there is none to start.
	if winutil.WaitUpdate(updateWait) {
		if c, err := dialEngine(time.Second); err == nil {
			return c, nil
		}
		return nil, errors.New("DMS² was being updated or removed: reconnect to the new engine")
	}
	if err := spawnEngine(); err != nil {
		return nil, err
	}
	var lastErr error
	// 50 ms steps, 200 tries: the same 10 s budget as the old 250 ms x 40.
	for range 200 {
		time.Sleep(50 * time.Millisecond)
		c, err := dialEngine(time.Second)
		if err == nil {
			return c, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

// updateWait is how long the host waits for an update before giving up.
const updateWait = 60 * time.Second

// startEngine launches dms-engine.exe from this directory, breaking away from
// the browser's job object so the engine survives the browser closing.
func startEngine() error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	return winutil.StartDetached(engineBeside(self))
}

// engineBeside is the engine the host at self starts: the one in its own folder, never a path from the environment or the PATH.
func engineBeside(self string) string { return filepath.Join(filepath.Dir(self), "dms-engine.exe") }

var errTooLong = errors.New("message too long")

// readFrame reads one length-prefixed message of at most max bytes. A longer
// one is read past, so the next can follow, and gives errTooLong with its
// first bytes.
func readFrame(r io.Reader, max int) ([]byte, error) {
	var n uint32
	if err := binary.Read(r, binary.LittleEndian, &n); err != nil {
		return nil, err
	}
	if int64(n) > int64(max) {
		head := make([]byte, min(int64(n), 256))
		if _, err := io.ReadFull(r, head); err != nil {
			return nil, err
		}
		if _, err := io.CopyN(io.Discard, r, int64(n)-int64(len(head))); err != nil {
			return nil, err
		}
		return head, errTooLong
	}
	buf := make([]byte, n)
	_, err := io.ReadFull(r, buf)
	return buf, err
}

func writeFrame(w io.Writer, msg []byte) error {
	if len(msg) == 0 {
		return nil
	}
	b := binary.LittleEndian.AppendUint32(make([]byte, 0, 4+len(msg)), uint32(len(msg)))
	_, err := w.Write(append(b, msg...))
	return err
}

// lockedWriter makes each Write whole when two goroutines share the writer.
type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}
