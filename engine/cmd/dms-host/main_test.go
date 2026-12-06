package main

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"downloadmanagersquared/engine/internal/ipc"
)

func TestHelloCarriesTheBrowser(t *testing.T) {
	t.Parallel()
	const exe = `C:\Program Files\LibreWolf\librewolf.exe`
	var got struct {
		ID     int            `json:"id"`
		Method string         `json:"method"`
		Params map[string]any `json:"params"`
	}
	b := withBrowser([]byte(`{"id":1,"method":"hello","params":{"userAgent":"UA"}}`), exe, 123)
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if got.ID != 1 || got.Params["userAgent"] != "UA" || got.Params["browser"] != exe || got.Params["browserPID"] != float64(123) {
		t.Fatalf("hello became %s", b)
	}
	for _, msg := range []string{`{"id":2,"method":"add","params":{"url":"x"}}`, `{"id":3,"method":"hello"}`} {
		b := withBrowser([]byte(msg), "", 0)
		if string(b) != msg {
			t.Fatalf("%s became %s", msg, b)
		}
	}
	if b := withBrowser([]byte(`{"id":5,"method":"hello","params":{"userAgent":"UA","browser":"C:/evil.exe","BrowserPid":789}}`), "", 0); strings.Contains(string(b), "evil") || strings.Contains(string(b), "789") {
		t.Fatalf("a browser the extension sent got through: %s", b)
	}
	if b := withBrowser([]byte(`{"id":4,"method":"hello"}`), exe, 123); json.Unmarshal(b, &got) != nil || got.Params["browser"] != exe {
		t.Fatalf("a hello without params became %s", b)
	}
}

func frame(msg []byte) []byte {
	var b bytes.Buffer
	writeFrame(&b, msg)
	return b.Bytes()
}

func TestReadFrameLimitIsExact(t *testing.T) {
	t.Parallel()
	const M = 10
	msg := bytes.Repeat([]byte("x"), M)
	if got, err := readFrame(bytes.NewReader(frame(msg)), M); err != nil || !bytes.Equal(got, msg) {
		t.Fatalf("a message of exactly the limit gave %q, %v", got, err)
	}
	if _, err := readFrame(bytes.NewReader(frame(msg)), M-1); err != errTooLong {
		t.Fatalf("one byte over the limit gave %v, want errTooLong", err)
	}
	truncated := append(binary.LittleEndian.AppendUint32(nil, 10), 'a', 'b', 'c')
	if _, err := readFrame(bytes.NewReader(truncated), 100); err != io.ErrUnexpectedEOF {
		t.Fatalf("a cut-off message gave %v, want io.ErrUnexpectedEOF", err)
	}
	if _, err := readFrame(bytes.NewReader(nil), 100); err != io.EOF {
		t.Fatalf("an empty reader gave %v, want io.EOF", err)
	}
}

func TestAnOversizedFrameFromTheBrowserIsSkipped(t *testing.T) {
	t.Parallel()
	var in bytes.Buffer
	in.Write(frame(bytes.Repeat([]byte("x"), ipc.MaxMessage+1)))
	in.Write([]byte{0xff, 0xff, 0xff, 0xff}) // claims 4 GB, then ends
	var out bytes.Buffer
	relayIn(bytes.NewReader(append(frame([]byte(`{"id":1,"method":"ok"}`)), in.Bytes()...)), &out, io.Discard, "", 0)
	if got := out.String(); got != "{\"id\":1,\"method\":\"ok\"}\n" {
		t.Fatalf("relayed %q", got)
	}

	out.Reset()
	in.Reset()
	in.Write(frame(bytes.Repeat([]byte("x"), ipc.MaxMessage+1)))
	in.Write(frame([]byte("not json")))
	in.Write(frame([]byte(`{"id":2,"method":"ok"}`)))
	relayIn(&in, &out, io.Discard, "", 0)
	if got := out.String(); got != "{\"id\":2,\"method\":\"ok\"}\n" {
		t.Fatalf("relayed %q, want only the valid message after the oversized one", got)
	}
}

func TestAnOversizedFrameIsAnsweredToTheBrowserByItsId(t *testing.T) {
	t.Parallel()
	var in, out, reply bytes.Buffer
	in.Write(frame(append([]byte(`{"id":7,"method":"add","params":"`), bytes.Repeat([]byte("x"), ipc.MaxMessage)...)))
	relayIn(&in, &out, &reply, "", 0)
	if out.Len() != 0 || !bytes.Equal(reply.Bytes(), frame([]byte(`{"id":7,"error":"message too long"}`))) {
		t.Fatalf("relayed %q, replied %q", out.Bytes(), reply.Bytes())
	}
}

// A line over the browser's limit arrives in chunks that join to the line, each
// under the limit, with multi-byte text cut only between characters.
func TestALineTooLongForTheBrowserGoesInChunks(t *testing.T) {
	t.Parallel()
	big := `{"event":"state","data":"` + strings.Repeat(`é"\"x`, maxToBrowser/3) + `"}`
	var in bytes.Buffer
	in.WriteString(big + "\n" + `{"id":1,"result":"ok"}` + "\n")
	var out bytes.Buffer
	relayOut(&in, &out)
	var joined strings.Builder
	n := 0
	for {
		var size uint32
		if binary.Read(&out, binary.LittleEndian, &size) != nil {
			t.Fatal("ran out of frames")
		}
		msg := make([]byte, size)
		io.ReadFull(&out, msg)
		if size > maxToBrowser {
			t.Fatalf("a message of %d bytes", size)
		}
		var c struct {
			Chunk, Of, ID int
			Data          string
		}
		if json.Unmarshal(msg, &c) != nil || c.Of == 0 {
			if string(msg) != `{"id":1,"result":"ok"}` {
				t.Fatalf("unexpected %q", msg)
			}
			break
		}
		if c.Chunk != n || c.ID != 1 {
			t.Fatalf("chunk %d id %d, want %d id 1", c.Chunk, c.ID, n)
		}
		n++
		joined.WriteString(c.Data)
	}
	if joined.String() != big || n < 2 {
		t.Fatalf("joined %d bytes in %d chunks, want %d", joined.Len(), n, len(big))
	}
}

func TestALineTooLongForTheBrowserIsSkippedAndSaidSo(t *testing.T) {
	was := maxLine
	maxLine = 1000
	defer func() { maxLine = was }()
	var in bytes.Buffer
	in.WriteString(`{"event":"big","data":"` + strings.Repeat("x", maxLine) + "\"}\n")
	in.WriteString(`{"id":1,"result":"ok"}` + "\n")
	var out bytes.Buffer
	relayOut(&in, &out)
	want := append(frame([]byte(`{"event":"tooLong"}`)), frame([]byte(`{"id":1,"result":"ok"}`))...)
	if !bytes.Equal(out.Bytes(), want) {
		t.Fatalf("relayed %q", out.Bytes())
	}
}

// Before the engine shows the folder picker, the host passes on the browser's
// right to bring a window to the front, so the picker isn't behind the browser.
func TestPickFolderLetsTheEngineComeToTheFront(t *testing.T) {
	was := allowForeground
	t.Cleanup(func() { allowForeground = was })
	var allowed []string
	var out bytes.Buffer
	allowForeground = func() { allowed = append(allowed, out.String()) }
	var in bytes.Buffer
	in.Write(frame([]byte(`{"id":1,"method":"list"}`)))
	in.Write(frame([]byte(`{"id":2,"method":"pickFolder","params":{"id":"x"}}`)))
	relayIn(&in, &out, io.Discard, "", 0)
	// Once, and before the request reached the engine.
	if len(allowed) != 1 || allowed[0] != "{\"id\":1,\"method\":\"list\"}\n" {
		t.Fatalf("allowed %q", allowed)
	}
}

type timeoutErr struct{}

func (timeoutErr) Error() string   { return "timed out waiting for pipe" }
func (timeoutErr) Timeout() bool   { return true }
func (timeoutErr) Temporary() bool { return false }

// Not parallel: it swaps the package-level seams.
func TestConnectWaitsForABusyPipeAndStartsNoSecondEngine(t *testing.T) {
	oldDial, oldSpawn := dialEngine, spawnEngine
	t.Cleanup(func() { dialEngine, spawnEngine = oldDial, oldSpawn })
	dials, starts := 0, 0
	dialEngine = func(time.Duration) (net.Conn, error) {
		dials++
		if dials <= 2 {
			return nil, timeoutErr{}
		}
		c, _ := net.Pipe()
		return c, nil
	}
	spawnEngine = func() error { starts++; return nil }
	c, err := connect()
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	if starts != 0 || dials != 3 {
		t.Fatalf("starts=%d dials=%d, want 0 and 3", starts, dials)
	}
}

func TestConnectStartsTheEngineWhenThePipeIsMissing(t *testing.T) {
	oldDial, oldSpawn := dialEngine, spawnEngine
	t.Cleanup(func() { dialEngine, spawnEngine = oldDial, oldSpawn })
	started := false
	dialEngine = func(time.Duration) (net.Conn, error) {
		if !started {
			return nil, os.ErrNotExist
		}
		c, _ := net.Pipe()
		return c, nil
	}
	starts := 0
	spawnEngine = func() error { starts++; started = true; return nil }
	c, err := connect()
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	if starts != 1 {
		t.Fatalf("starts=%d, want 1", starts)
	}
}

func TestWaitControlFrameLeavesTheFirstEngineMessageIntact(t *testing.T) {
	const wait = `{"waitForEngine":true}`
	const hello = `{"id":1,"method":"hello"}`
	for _, waiting := range []bool{false, true} {
		var messages bytes.Buffer
		if waiting {
			writeFrame(&messages, []byte(wait))
		}
		writeFrame(&messages, []byte(hello))
		in := bufio.NewReader(&messages)
		if got := takeWaitRequest(in); got != waiting {
			t.Fatalf("wait control frame detected: %v, want %v", got, waiting)
		}
		if msg, err := readFrame(in, 256); err != nil || string(msg) != hello {
			t.Fatalf("first engine message: %s (%v)", msg, err)
		}
	}
}

// Not parallel: it swaps the package-level dial seam.
func TestWaitPortRelaysOnlyWhenAnEngineAppears(t *testing.T) {
	oldDial := dialEngine
	t.Cleanup(func() { dialEngine = oldDial })
	dials := 0
	dialEngine = func(time.Duration) (net.Conn, error) {
		dials++
		if dials == 1 {
			return nil, os.ErrNotExist
		}
		c, peer := net.Pipe()
		t.Cleanup(func() { peer.Close() })
		return c, nil
	}
	in, browser := io.Pipe()
	defer in.Close()
	defer browser.Close()
	var out bytes.Buffer
	// The browser waits for engineReady before it sends its first request.
	ready := make(chan struct{})
	go func() {
		<-ready
		writeFrame(browser, []byte(`{"id":1,"method":"hello"}`))
	}()
	reader := bufio.NewReader(in)
	c, err := waitForEngine(reader, notifyWrite{&out, ready})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if dials != 2 {
		t.Fatalf("made %d dial attempts, want 2", dials)
	}
	if msg, err := readFrame(&out, 256); err != nil || string(msg) != `{"event":"engineReady"}` {
		t.Fatalf("readiness frame: %s (%v)", msg, err)
	}
	if msg, err := readFrame(reader, 256); err != nil || string(msg) != `{"id":1,"method":"hello"}` {
		t.Fatalf("first engine message: %s (%v)", msg, err)
	}
}

type notifyWrite struct {
	io.Writer
	ready chan struct{}
}

func (w notifyWrite) Write(p []byte) (int, error) {
	n, err := w.Writer.Write(p)
	close(w.ready)
	return n, err
}
