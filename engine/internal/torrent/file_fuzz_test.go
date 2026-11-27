package torrent

import (
	"runtime"
	"testing"
	"time"
)

// FuzzParseFile: ParseFile on any bytes (a .torrent from the web) returns a
// magnet link or an error, within a second and a bounded allocation, and never
// panics. Run: go test -run=^$ -fuzz=FuzzParseFile
func FuzzParseFile(f *testing.F) {
	pieces := string(make([]byte, 20))
	f.Add([]byte("d4:infod6:lengthi5e4:name1:a12:piece lengthi16384e6:pieces20:" + pieces + "ee"))
	f.Add([]byte("d8:announce14:http://t/a?k=Pe4:infod5:filesld6:lengthi3e4:pathl2:..1:xeee4:name1:a12:piece lengthi16384e6:pieces20:" + pieces + "ee"))
	f.Add([]byte("d4:infod6:lengthi99999999999999e4:name3:../x12:piece lengthi1e6:pieces20:" + pieces + "ee"))
	f.Add([]byte("d4:infod6:lengthi5e4:name1:a12:piece lengthi0e6:pieces0:ee"))
	f.Add([]byte("d4:infod5:filesld6:lengthi1e4:pathl1:aeee4:name1:a12:piece lengthi16384e6:pieces20:" + pieces + "ee"))
	f.Add([]byte("llllllllllllllllllllllllllllllllllllllllllllllllllllllllllllllllllllllllllll"))
	f.Add([]byte("i"))
	f.Add([]byte(nil))
	f.Fuzz(func(t *testing.T, b []byte) {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		start := time.Now()
		ParseFile(b)
		if took := time.Since(start); took > time.Second {
			t.Fatalf("took %v", took)
		}
		runtime.ReadMemStats(&after)
		if n := after.TotalAlloc - before.TotalAlloc; n > 256<<20 {
			t.Fatalf("allocated %d MiB", n>>20)
		}
	})
}
