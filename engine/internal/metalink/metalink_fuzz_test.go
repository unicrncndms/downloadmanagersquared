package metalink

import (
	"runtime"
	"testing"
	"time"
)

// FuzzParse: Parse on any bytes returns files or an error, within a second and
// a bounded allocation, and never panics. Run: go test -run=^$ -fuzz=FuzzParse
func FuzzParse(f *testing.F) {
	f.Add([]byte(sample))
	f.Add([]byte(`<metalink xmlns="urn:ietf:params:xml:ns:metalink"><file name="../x"><size>-1</size><url>file:///c:/x</url></file></metalink>`))
	f.Add([]byte(`<metalink xmlns="urn:ietf:params:xml:ns:metalink"><file name="a"><size>9223372036854775808</size><url priority="0">http://127.0.0.1/a</url></file></metalink>`))
	f.Add([]byte(`<!DOCTYPE x [<!ENTITY a "aaaa"><!ENTITY b "&a;&a;&a;&a;">]><metalink xmlns="urn:ietf:params:xml:ns:metalink"/>`))
	f.Add([]byte(`<metalink`))
	f.Add([]byte(nil))
	f.Fuzz(func(t *testing.T, b []byte) {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		start := time.Now()
		Parse(b)
		if took := time.Since(start); took > time.Second {
			t.Fatalf("took %v", took)
		}
		runtime.ReadMemStats(&after)
		if n := after.TotalAlloc - before.TotalAlloc; n > 256<<20 {
			t.Fatalf("allocated %d MiB", n>>20)
		}
	})
}
