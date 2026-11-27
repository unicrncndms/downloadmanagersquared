package archive

import (
	"bytes"
	"testing"
)

// FuzzReadSevenZip: Read and Need on any bytes return a result or an error,
// within a second and a bounded allocation, and never panic. The seeds are the
// test archives (solid, one block per file, plain and encrypted header, BCJ2, a
// split part), hand-written ones, and each cut at its head and its tail, so
// the mutations land in the start header and the list of files.
func FuzzReadSevenZip(f *testing.F) {
	for _, n := range []string{"solid.7z", "nonsolid.7z", "plainheader.7z", "bcj2.7z", "password.7z", "password-header.7z", "split-solid.7z.001", "split-solid.7z.003"} {
		addCuts(f, seedFile(f, n))
	}
	addCuts(f, sevenZipBytes(szOf("a.txt", "hello"), szOf("d/b.txt", "world"), szFile{name: "d", empty: true, dir: true}))
	addCuts(f, sevenZipBytes(szFile{name: "bomb", data: []byte("tiny"), usize: 1 << 50}))
	addCuts(f, sevenZipBytes(szFile{name: "../x", data: []byte("x"), attr: 0x8000 | 0o120777<<16}))
	f.Add([]byte(nil))
	f.Fuzz(func(t *testing.T, b []byte) {
		bounded(t, func() {
			Read(bytes.NewReader(b), int64(len(b)))
			Need(bytes.NewReader(b), int64(len(b)), TailGuess)
		})
	})
}
