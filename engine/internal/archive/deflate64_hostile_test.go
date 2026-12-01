package archive

import (
	"os"
	"path/filepath"
	"testing"
)

// A Deflate64 entry whose stream is garbage, or cut short, fails that entry and
// the extraction goes on: nothing panics out of Extract. (An entry that unpacks
// past its declared size is in zip_hostile_test.go.)
func TestHostileDeflate64EntriesFailTheEntryNotTheExtraction(t *testing.T) {
	t.Parallel()
	badStreams := map[string][]byte{
		"noise":           random(2000),
		"block type 3":    {0x07},
		"bad stored":      {0x01, 0x05, 0x00, 0x00, 0x00, 'x'},
		"cut short":       {0x00, 0xff, 0xff, 0x00, 0x00, 1, 2, 3},
		"far match first": {0x03, 0x0a, 0x00},
	}
	for name, stream := range badStreams {
		t.Run(name, func(t *testing.T) {
			b := hostileZip([]hostileEntry{{name: "a.bin", method: Deflate64, data: stream, usize: 100}, storedEntry("ok.txt", "fine")}, false)
			dir, res := extractWhole(t, b)
			if len(res.Failed) != 1 || res.Failed[0].Entry.Name != "a.bin" {
				t.Fatalf("failed %v, want just a.bin", res.Failed)
			}
			if got, _ := os.ReadFile(filepath.Join(dir, "ok.txt")); string(got) != "fine" {
				t.Fatal("the good entry wasn't extracted")
			}
			if l := leftovers(t, dir); len(l) > 0 {
				t.Fatalf("left %v", l)
			}
		})
	}
}
