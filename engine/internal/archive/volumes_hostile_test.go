package archive

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"sync"
	"testing"
	"time"
)

// A RAR header that asks for part 10,000 of a set that has three: the poll in
// volumeFS.Open ends once the download stops (the gate closes).
func TestAskingForAPartThatNeverComesEndsWhenTheDownloadStops(t *testing.T) {
	t.Parallel()
	d := newDownload(t, make([]byte, 100))
	p := NewParts([]int64{100})
	p.Set(0, Sparse(d.f))
	g := newGate(d.f)
	v := &volumeFS{p, g}
	done := make(chan error, 1)
	go func() {
		_, err := v.Open("v.part10000.rar")
		done <- err
	}()
	time.Sleep(150 * time.Millisecond)
	select {
	case err := <-done:
		t.Fatalf("returned early: %v", err)
	default:
	}
	if p.Waiting() != 10000 {
		t.Fatalf("waiting for part %d, want 10000", p.Waiting())
	}
	g.close()
	select {
	case err := <-done:
		if !errors.Is(err, errStopped) {
			t.Fatalf("%v, want errStopped", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the poll didn't end when the gate closed")
	}
}

// Part numbers in odd spellings: read as the number they say, or not at all;
// a number too big for an int is the largest int, a part that never comes.
func TestOddPartNamesAreReadOrRefusedWithoutAWrongSet(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, set string
		part      int
		ok        bool
	}{
		{"x.part0000000001.rar", "x.rar", 1, true},
		{"x.part1.rar", "x.rar", 1, true},
		{"x.r999", "x.rar", 1001, true},
		{"x.R00", "x.rar", 2, true},
		{"x.part99999999999999999999999.rar", "x.rar", math.MaxInt, true},
		{"x.part0.rar", "x.rar", 0, true},
		{"x.part-1.rar", "x.part-1.rar", 1, true}, // a plain .rar named oddly
		{"x.r9", "", 0, false},
		{"x.part1.rar.", "", 0, false},
		{".part1.rar", ".part1.rar", 1, true},
		{"a|b.part2.rar", "a|b.rar", 2, true},
	} {
		set, part, ok := PartOf(c.name)
		if set != c.set || part != c.part || ok != c.ok {
			t.Errorf("PartOf(%q) = %q, %d, %v; want %q, %d, %v", c.name, set, part, ok, c.set, c.part, c.ok)
		}
	}
}

// Sets are kept apart by folder and by name; only case is folded (Windows does
// the same, so two names differing in case are one file there). A name can't
// hold the "|" the key joins with, because CleanPart takes it out.
func TestSetKeysKeepSetsApart(t *testing.T) {
	t.Parallel()
	if SetKey(`C:\a`, "m.rar") == SetKey(`C:\b`, "m.rar") {
		t.Error("two folders share a set")
	}
	if SetKey(`C:\a`, "m.rar") == SetKey(`C:\a`, "n.rar") {
		t.Error("two names share a set")
	}
	if SetKey(`C:\a`, "M.RAR") != SetKey(`c:\A`, "m.rar") {
		t.Error("case makes two sets of one file")
	}
	if got := CleanPart("a|b"); got != "a_b" {
		t.Errorf("CleanPart(a|b) = %q", got)
	}
}

// A part of size 0, and a set with a zero-length part among the others, don't
// panic Open, ReadAt or Cut.
func TestAZeroLengthPartIsHandled(t *testing.T) {
	t.Parallel()
	p := NewParts([]int64{0, 5, 0})
	d := newDownload(t, []byte("hello"))
	d.arrive(0, 5)
	p.Set(0, Sparse(d.f))
	p.Set(1, Sparse(d.f))
	p.Set(2, Sparse(d.f))
	g := newGate(d.f)
	v := &volumeFS{p, g}
	for n := 1; n <= 3; n++ {
		f, err := v.Open(fmt.Sprintf("v.part%d.rar", n))
		if err != nil {
			t.Fatalf("part %d: %v", n, err)
		}
		st, _ := f.Stat()
		if want := []int64{0, 5, 0}[n-1]; st.Size() != want {
			t.Fatalf("part %d size %d", n, st.Size())
		}
	}
	buf := make([]byte, 5)
	if n, err := p.ReadAt(buf, 0); n != 5 || err != nil || string(buf) != "hello" {
		t.Fatalf("%d %v %q", n, err, buf)
	}
	p.Cut(Range{0, 5})
	p.Cut(Range{5, 5})
}

// Parts.Grow while the decompressor reads, with every kind of read at once,
// stays bounded and never panics.
func TestGrowWhileReadingIsBounded(t *testing.T) {
	t.Parallel()
	d := newDownload(t, make([]byte, 1000))
	d.arrive(0, 1000)
	p := NewParts([]int64{1000})
	p.Set(0, Sparse(d.f))
	var wg sync.WaitGroup
	stop := make(chan struct{})
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			buf := make([]byte, 64)
			for {
				select {
				case <-stop:
					return
				default:
				}
				n := p.Len()
				p.Span(n - 1)
				p.ReadAt(buf, 990)
				p.Cut(Range{0, p.total() + 1000})
				p.Waiting()
				p.Free(0, 10)
			}
		}()
	}
	for i := range 2000 {
		p.Grow(int64(i % 7)) // hostile order: sizes 0 to 6, some zero
	}
	close(stop)
	wg.Wait()
	if p.Len() != 2001 {
		t.Fatalf("%d parts", p.Len())
	}
}

// Two servers giving different bytes for the same part: a byte changed in part
// 2 of a real set fails the RAR (its CRC32), it is never extracted as if right.
func TestAPartWithOtherBytesFailsTheSetNotSilently(t *testing.T) {
	lowerLarge(t, 1<<10, 16<<10)
	for _, flip := range []int{3, 4} { // 3: a byte of part 2's data, 4: of part 3's
		var ds []*download
		var sizes []int64
		for i := 1; i <= 3; i++ {
			b := slices.Clone(testdata7z(t, fmt.Sprintf("volume.part%d.rar", i)))
			if i == flip-1 {
				b[len(b)/2] ^= 0x55
			}
			ds = append(ds, newDownload(t, b))
			sizes = append(sizes, int64(len(b)))
			ds[i-1].arrive(0, sizes[i-1])
		}
		p := NewParts(sizes)
		for i, d := range ds {
			p.Set(i, Sparse(d.f))
		}
		a, err := ReadVolumes(p, "")
		if err != nil {
			t.Fatal(err)
		}
		out := t.TempDir()
		x, err := NewExtractorFrom(a, p, out, nil)
		if err != nil {
			t.Fatal(err)
		}
		missing := []Range{{p.total(), OpenEnd}}
		var failed bool
		for end := time.Now().Add(10 * time.Second); !failed && !x.Finished() && time.Now().Before(end); {
			r, err := x.Extract(context.Background(), missing)
			if err != nil {
				t.Fatalf("flip %d: %v", flip, err)
			}
			failed = len(r.Failed) > 0
			time.Sleep(10 * time.Millisecond)
		}
		x.Close()
		if !failed {
			t.Errorf("flip %d: the set with a changed part was not reported", flip)
		}
	}
}
