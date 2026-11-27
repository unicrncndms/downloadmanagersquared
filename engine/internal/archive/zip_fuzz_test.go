package archive

import (
	"bytes"
	"testing"
)

// FuzzReadZip: Read and Need on any bytes return a result or an error, within
// a second and a bounded allocation, and never panic. The seeds are valid,
// truncated and hand-damaged ZIPs. Run it with go test -run=^$ -fuzz=FuzzReadZip.
func FuzzReadZip(f *testing.F) {
	addCuts(f, seedZip())
	addCuts(f, hostileZip([]hostileEntry{storedEntry("x", "y"), {name: "big", method: Deflate, data: []byte{3, 0}, usize: 1 << 62}}, true))
	addCuts(f, hostileZip([]hostileEntry{storedEntry("../x", "y"), storedEntry(`C:\y`, "z")}, false))
	addCuts(f, seedFile(f, "deflate64.zip"))
	addCuts(f, seedFile(f, "split7.zip.003"))
	f.Add([]byte(nil))
	f.Fuzz(func(t *testing.T, b []byte) {
		bounded(t, func() {
			Read(bytes.NewReader(b), int64(len(b)))
			Need(bytes.NewReader(b), int64(len(b)), TailGuess)
		})
	})
}
