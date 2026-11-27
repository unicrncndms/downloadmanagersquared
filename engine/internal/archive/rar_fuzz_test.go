package archive

import (
	"bytes"
	"testing"
)

// FuzzReadRar: Read and Need on any bytes return a result or an error, within
// a second and a bounded allocation, and never panic. The seeds are the RAR5
// and RAR4 test archives (plain and encrypted, solid, a volume), hand-written
// ones, and each cut at its front and its tail.
func FuzzReadRar(f *testing.F) {
	for _, n := range []string{"solid.rar", "nonsolid.rar", "rar4.rar", "rar4-header.rar", "password.rar", "password-header.rar", "volume.part1.rar", "rar4-volume.part2.rar"} {
		addCuts(f, seedFile(f, n))
	}
	addCuts(f, rar5Bytes(rarFile{name: "d/a.txt", data: []byte("hello")}, rarFile{name: "../x", data: []byte("y")}))
	addCuts(f, rar5Bytes(rarFile{name: "a", data: []byte("x"), method: 3, dictBits: 15, unknown: true}))
	addCuts(f, rar5Bytes(rarFile{name: "a", data: []byte("tiny"), usize: 1<<64 - 1}, rarFile{name: "l", redirect: 1, target: "../x"}))
	f.Add([]byte(nil))
	f.Fuzz(func(t *testing.T, b []byte) {
		bounded(t, func() {
			Read(bytes.NewReader(b), int64(len(b)))
			Need(bytes.NewReader(b), int64(len(b)), TailGuess)
		})
	})
}
