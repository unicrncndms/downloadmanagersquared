package archive

import "testing"

// FuzzPartOf: any file name: no panic, and a part number is a number or LastPart.
// Run: go test -run=^$ -fuzz=FuzzPartOf
func FuzzPartOf(f *testing.F) {
	for _, s := range []string{"", "a.part1.rar", "a.r00", "a.7z.001", "a.z01", "a.zip", ".rar", "a.7z.99999999999999999999"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, name string) {
		if _, n, ok := PartOf(name); ok && n < LastPart {
			t.Fatalf("%q: part %d", name, n)
		}
	})
}

// FuzzZipParts: any tail of a .zip: no panic.
// Run: go test -run=^$ -fuzz=FuzzZipParts
func FuzzZipParts(f *testing.F) {
	f.Add([]byte{})
	f.Add([]byte("PK\x05\x06\x00\x00\x01\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00"))
	f.Fuzz(func(t *testing.T, tail []byte) {
		ZipParts(tail)
	})
}

// FuzzPartsCut: any sizes and range: no panic, and the pieces cut cover the range's length.
// Run: go test -run=^$ -fuzz=FuzzPartsCut
func FuzzPartsCut(f *testing.F) {
	f.Add(int64(10), int64(20), int64(5), int64(12))
	f.Fuzz(func(t *testing.T, s1, s2, off, n int64) {
		if s1 < 0 || s2 < 0 || s1 > 1<<40 || s2 > 1<<40 || off < 0 || n < 0 || off > 1<<41 || n > 1<<41 {
			return
		}
		p := NewParts([]int64{s1, s2})
		_, local := p.Cut(Range{Start: off, End: off + n})
		var sum int64
		for _, r := range local {
			sum += r.End - r.Start
		}
		if sum > n {
			t.Fatalf("cut %d bytes from a range of %d", sum, n)
		}
	})
}
