package ipc

import (
	"bufio"
	"bytes"
	"testing"
	"time"
)

// FuzzReadLine: the pipe's line reader on any bytes: lines of at most max, a
// longer one is skipped, no panic, quick. Run: go test -run=^$ -fuzz=FuzzReadLine
func FuzzReadLine(f *testing.F) {
	f.Add([]byte("{\"a\":1}\n{\"b\":2}\n"), 64)
	f.Add(bytes.Repeat([]byte("x"), 5000), 64)
	f.Add(append(bytes.Repeat([]byte("x"), 5000), '\n', 'y', '\n'), 64)
	f.Add([]byte("\n\n\n"), 1)
	f.Add([]byte(nil), 0)
	f.Fuzz(func(t *testing.T, b []byte, max int) {
		if max < 0 || max > 1<<20 {
			t.Skip()
		}
		start := time.Now()
		r := bufio.NewReaderSize(bytes.NewReader(b), 16)
		for range len(b) + 2 {
			line, err := ReadLine(r, max)
			if err == nil && len(line) > max {
				t.Fatalf("a line of %d bytes over a max of %d", len(line), max)
			}
			if err != nil && len(line) == 0 && r.Buffered() == 0 {
				break
			}
		}
		if took := time.Since(start); took > time.Second {
			t.Fatalf("took %v", took)
		}
	})
}
