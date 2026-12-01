package archive

import (
	"bytes"
	"testing"
)

// An archive may not say it unpacks to more than maxTotal, so the room check
// (Total plus a margin) can't wrap round to a small number.
func TestATotalAboveWhatAnyDriveHoldsIsRefused(t *testing.T) {
	t.Parallel()
	b := hostileZip([]hostileEntry{{name: "a", method: Deflate, data: []byte{3, 0}, usize: maxTotal + 1}}, true)
	if _, err := Read(bytes.NewReader(b), int64(len(b))); err == nil {
		t.Fatal("read an entry of more than 1 EiB")
	}
	b = hostileZip([]hostileEntry{{name: "a", method: Deflate, data: []byte{3, 0}, usize: maxTotal}}, true)
	if _, err := Read(bytes.NewReader(b), int64(len(b))); err != nil {
		t.Fatalf("an entry of exactly maxTotal: %v", err)
	}
}
