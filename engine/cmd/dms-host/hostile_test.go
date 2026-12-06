package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"downloadmanagersquared/engine/internal/ipc"
)

func TestReadFrameHostileLengths(t *testing.T) {
	t.Parallel()
	le := func(n uint32) []byte { return binary.LittleEndian.AppendUint32(nil, n) }
	// Length 0: an empty message, not an error and not a panic.
	if b, err := readFrame(bytes.NewReader(le(0)), ipc.MaxMessage); err != nil || len(b) != 0 {
		t.Fatalf("length 0: %q, %v", b, err)
	}
	// 0xFFFFFFFF with nothing after, and with a short body: an error, nothing like 4 GB allocated.
	for _, in := range [][]byte{le(0xFFFFFFFF), append(le(0xFFFFFFFF), "abc"...)} {
		if _, err := readFrame(bytes.NewReader(in), ipc.MaxMessage); err == nil {
			t.Fatalf("%x read", in)
		}
	}
	// EOF in the length prefix and in the body.
	for _, in := range [][]byte{{1, 0}, append(le(10), "abc"...)} {
		if _, err := readFrame(bytes.NewReader(in), ipc.MaxMessage); err == nil {
			t.Fatalf("%x read", in)
		}
	}
	// Just over the max: skipped and said so, with at most the head kept.
	b, err := readFrame(bytes.NewReader(append(le(ipc.MaxMessage+1), make([]byte, ipc.MaxMessage+1)...)), ipc.MaxMessage)
	if err != errTooLong || len(b) > 256 {
		t.Fatalf("over the max: %d bytes, %v", len(b), err)
	}
}

func FuzzReadFrame(f *testing.F) {
	f.Add([]byte{0, 0, 0, 0})
	f.Add([]byte{0xff, 0xff, 0xff, 0xff})
	f.Add([]byte{3, 0, 0, 0, 'a', 'b', 'c'})
	f.Add([]byte{10, 0, 0, 0, 'a'})
	f.Add([]byte{1, 0})
	f.Fuzz(func(t *testing.T, in []byte) {
		const max = 1 << 10
		b, err := readFrame(bytes.NewReader(in), max)
		if err == nil && len(b) > max {
			t.Fatalf("frame of %d bytes over the max %d", len(b), max)
		}
		if err == errTooLong && len(b) > 256 {
			t.Fatalf("%d bytes returned with %v", len(b), err)
		}
	})
}

// The hello that reaches the engine always has the host's own finding as "browser", wherever the page hid its own.
func TestHelloBrowserIsAlwaysTheHosts(t *testing.T) {
	t.Parallel()
	const exe = `C:\Program Files\Mozilla Firefox\firefox.exe`
	for _, msg := range []string{
		`{"id":1,"method":"hello","params":"string"}`,
		`{"id":1,"method":"hello","params":["browser","C:\\evil.exe"]}`,
		`{"id":1,"method":"hello","params":{"browser":"C:\\evil.exe"}}`,
		`{"id":1,"method":"hello","params":{"browser":"C:\\evil.exe","browser":"C:\\evil2.exe"}}`,
		`{"id":1,"method":"hello","params":{"BROWSER":"C:\\evil.exe","browserPID":789,"BrowserPid":790}}`,
		`{"id":1,"method":"hello","params":{"x":{"browser":"C:\\evil.exe"},"userAgent":"UA"}}`,
		`{"id":1,"method":"hello","params":null}`,
	} {
		var out bytes.Buffer
		relayIn(bytes.NewReader(frame([]byte(msg))), &out, io.Discard, exe, 123)
		if out.Len() == 0 {
			continue // refused as unusable: nothing reached the engine
		}
		var got struct {
			Params map[string]json.RawMessage `json:"params"`
		}
		if json.Unmarshal(out.Bytes(), &got) != nil {
			continue // params that are not an object: the engine reads no browser from them
		}
		var b string
		json.Unmarshal(got.Params["browser"], &b)
		if b != exe || string(got.Params["browserPID"]) != "123" || got.Params["BROWSER"] != nil || got.Params["BrowserPid"] != nil {
			t.Fatalf("%s became %s: want the host's exe and PID", msg, out.Bytes())
		}
	}
}

// The host's stdin is the browser's: a pickFolder from it is the user's click, and
// each one is passed on with the foreground grant. A pipe client never reaches the
// host (it is another process on the engine's pipe), so there is nothing to limit here.
func TestEveryPickFolderFromTheBrowserGrantsTheForeground(t *testing.T) {
	var grants int
	old := allowForeground
	allowForeground = func() { grants++ }
	t.Cleanup(func() { allowForeground = old })
	var in, out bytes.Buffer
	for range 5 {
		in.Write(frame([]byte(`{"id":1,"method":"pickFolder"}`)))
	}
	in.Write(frame([]byte(`{"id":2,"method":"add"}`)))
	relayIn(&in, &out, io.Discard, "", 0)
	if grants != 5 || strings.Count(out.String(), "\n") != 6 {
		t.Fatalf("%d grants, relayed %q", grants, out.String())
	}
}

func TestTheHostStartsTheEngineBesideItself(t *testing.T) {
	t.Parallel()
	for self, want := range map[string]string{
		`C:\Program Files\DMS\dms-host.exe`:        `C:\Program Files\DMS\dms-engine.exe`,
		`C:\Users\x\Downloads\copy\dms-host.exe`:   `C:\Users\x\Downloads\copy\dms-engine.exe`,
		`C:\Users\x\Downloads\copy\sub\..\a\h.exe`: `C:\Users\x\Downloads\copy\a\dms-engine.exe`,
	} {
		if got := engineBeside(self); got != want {
			t.Errorf("host %s starts %s, want %s", self, got, want)
		}
	}
}
