package cdp

import (
	"bytes"
	"io"
	"testing"
	"time"
)

type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }

// FuzzBrowserRead: the stream the engine's own browser writes to its pipe, any
// bytes: replies and events are read until it ends, with no panic and no hang.
// Run: go test -run=^$ -fuzz=FuzzBrowserRead
func FuzzBrowserRead(f *testing.F) {
	f.Add([]byte("{\"id\":1,\"result\":{}}\x00{\"method\":\"Page.loadEventFired\",\"params\":{}}\x00"))
	f.Add([]byte("{\"id\":9223372036854775807,\"error\":{\"message\":\"x\"}}\x00"))
	f.Add([]byte("{\"method\":\"Target.attachedToTarget\",\"sessionId\":\"s\",\"params\":{\"a\":[[[[[[]]]]]]}}\x00"))
	f.Add([]byte("not json\x00\x00\x00"))
	f.Add(bytes.Repeat([]byte("x"), 3<<20))
	f.Add([]byte(nil))
	f.Fuzz(func(t *testing.T, b []byte) {
		br := newBrowser(bytes.NewReader(b), nopWriteCloser{io.Discard}, func(Event) {})
		select {
		case <-br.Done():
		case <-time.After(2 * time.Second):
			t.Fatal("the reader did not end with its input")
		}
		br.Close()
	})
}
