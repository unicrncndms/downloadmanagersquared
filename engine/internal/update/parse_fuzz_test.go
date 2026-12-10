package update

import "testing"

// FuzzVersion: any version text (from the release feed): no panic, and Newer
// is never true both ways.
// Run: go test -run=^$ -fuzz=FuzzVersion
func FuzzVersion(f *testing.F) {
	for _, s := range []string{"", "v1.2.3", "1.2", "1.2.3.4", "v-1.0.0", "99999999999999999999.0.0", "1.2.3-rc1"} {
		f.Add(s, "v1.0.0")
	}
	f.Fuzz(func(t *testing.T, a, b string) {
		parse(a)
		if Newer(a, b) && Newer(b, a) {
			t.Fatalf("%q and %q are each newer than the other", a, b)
		}
	})
}
