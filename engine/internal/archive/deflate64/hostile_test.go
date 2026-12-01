package deflate64

import (
	"bytes"
	"compress/flate"
	"errors"
	"io"
	"testing"
	"time"
)

// bitw writes the bits of a DEFLATE stream, low bit first.
type bitw struct {
	b  []byte
	nb uint
}

func (w *bitw) bits(v uint32, n uint) *bitw {
	for i := uint(0); i < n; i++ {
		if w.nb%8 == 0 {
			w.b = append(w.b, 0)
		}
		w.b[len(w.b)-1] |= byte(v>>i&1) << (w.nb % 8)
		w.nb++
	}
	return w
}

// code writes a Huffman code: its bits go high bit first.
func (w *bitw) code(v uint32, n uint) *bitw {
	for i := int(n) - 1; i >= 0; i-- {
		w.bits(v>>uint(i)&1, 1)
	}
	return w
}

// lit writes a symbol of the fixed literal/length code.
func (w *bitw) sym(s int) *bitw {
	switch {
	case s < 144:
		return w.code(uint32(0x30+s), 8)
	case s < 256:
		return w.code(uint32(0x190+s-144), 9)
	case s < 280:
		return w.code(uint32(s-256), 7)
	}
	return w.code(uint32(0xc0+s-280), 8)
}

// fixed starts a final block coded with the fixed codes.
func fixed() *bitw { return (&bitw{}).bits(1, 1).bits(1, 2) }

func decode(b []byte) ([]byte, error) {
	return io.ReadAll(io.LimitReader(NewReader(bytes.NewReader(b)), 8<<20))
}

func TestADistanceBeyondTheWindowIsCorrupt(t *testing.T) {
	t.Parallel()
	// 'a', then a copy of 3 from 2 back: only one byte is behind it.
	b := fixed().sym('a').sym(257).code(1, 5).sym(256).b
	if _, err := decode(b); !errors.As(err, new(CorruptInputError)) {
		t.Fatalf("err %v, want CorruptInputError", err)
	}
	// Distance code 31, as far back as Deflate64 goes (64 KiB), with nothing there.
	b = fixed().sym('a').sym(257).code(31, 5).bits(0, 14).sym(256).b
	if _, err := decode(b); !errors.As(err, new(CorruptInputError)) {
		t.Fatalf("far: err %v, want CorruptInputError", err)
	}
}

// Length code 285 is 3 plus 16 extra bits in Deflate64 (258 in DEFLATE): the
// table is pinned, so a copy of 1000 from 1 back gives 1001 bytes.
func TestLengthCode285IsThreePlus16BitsInDeflate64(t *testing.T) {
	t.Parallel()
	b := fixed().sym('a').sym(285).bits(997, 16).code(0, 5).sym(256).b
	got, err := decode(b)
	if err != nil || !bytes.Equal(got, bytes.Repeat([]byte("a"), 1001)) {
		t.Fatalf("%d bytes, err %v, want 1001 'a'", len(got), err)
	}
	// The longest copy: 3 + 65535.
	b = fixed().sym('a').sym(285).bits(65535, 16).code(0, 5).sym(256).b
	if got, err = decode(b); err != nil || len(got) != 1+3+65535 {
		t.Fatalf("%d bytes, err %v", len(got), err)
	}
	// Codes 286 and 287 mean nothing.
	for _, s := range []int{286, 287} {
		if _, err := decode(fixed().sym('a').sym(s).sym(256).b); !errors.As(err, new(CorruptInputError)) {
			t.Fatalf("code %d: err %v, want CorruptInputError", s, err)
		}
	}
}

// A dynamic block that gives no literal or length code a length has no end
// marker either: corrupt, not a panic or a hang.
func TestADynamicBlockWithNoLiteralCodesIsCorrupt(t *testing.T) {
	t.Parallel()
	w := (&bitw{}).bits(1, 1).bits(2, 2) // final, dynamic
	w.bits(0, 5).bits(0, 5).bits(0, 4)   // 257 literals, 1 distance, 4 code length codes
	w.bits(0, 3).bits(0, 3).bits(1, 3).bits(1, 3)
	// Code length codes: 0 is "0", 18 is "1"; 258 lengths all zero (138 and 120 of them).
	w.code(1, 1).bits(138-11, 7).code(1, 1).bits(120-11, 7)
	w.code(0, 1) // whatever follows
	done := make(chan error, 1)
	go func() { _, err := decode(w.b); done <- err }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("no error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("hang")
	}
}

// A stored block's length and its one's complement have to agree (the other
// cases are in TestInflateRefusesBadInput).
func TestAStoredBlockWithABadComplementIsCorrupt(t *testing.T) {
	t.Parallel()
	for _, nlen := range []uint16{0, 0x0004, 0xfffe, 0x5} {
		b := []byte{1, 5, 0, byte(nlen), byte(nlen >> 8), 'h', 'e', 'l', 'l', 'o'}
		if _, err := decode(b); !errors.As(err, new(CorruptInputError)) {
			t.Fatalf("complement %#x: err %v, want CorruptInputError", nlen, err)
		}
	}
}

// endless is non-final stored blocks of zeros for ever.
type endless struct{ left []byte }

func (e *endless) Read(p []byte) (int, error) {
	if len(e.left) == 0 {
		e.left = append([]byte{0x00, 0xff, 0xff, 0x00, 0x00}, make([]byte, 0xffff)...)
	}
	n := copy(p, e.left)
	e.left = e.left[n:]
	return n, nil
}

// A stream that never ends is cut where the reader above it says: the decoder
// holds a 64 KiB window, not what it has seen.
func TestAnEndlessStreamStopsAtTheLimit(t *testing.T) {
	t.Parallel()
	start := time.Now()
	n, err := io.Copy(io.Discard, io.LimitReader(NewReader(&endless{}), 100<<20))
	if n != 100<<20 || err != nil {
		t.Fatalf("%d bytes, err %v", n, err)
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Fatalf("took %v", took)
	}
}

// seeds are what FuzzInflate starts from: the cases above and valid streams.
func seeds(t testing.TB) [][]byte {
	text := words()[:2000]
	return [][]byte{
		deflated(t, flate.BestCompression, text),
		deflated(t, flate.NoCompression, text),
		deflated(t, flate.BestSpeed, text),
		{0x07},
		{0x01, 0x05, 0x00, 0x00, 0x00, 'x'},
		fixed().sym('a').sym(257).code(1, 5).sym(256).b,
		fixed().sym('a').sym(285).bits(997, 16).code(0, 5).sym(256).b,
		fixed().sym('a').sym(286).sym(256).b,
		fixed().sym('a').sym(257).code(31, 5).bits(0, 14).sym(256).b,
		(&bitw{}).bits(1, 1).bits(2, 2).bits(0, 14).bits(0, 12).code(1, 1).bits(127, 7).code(1, 1).bits(109, 7).b,
		(&bitw{}).bits(1, 1).bits(2, 2).bits(31, 5).bits(31, 5).bits(15, 4).b,
	}
}

// Every seed of the fuzz target decodes to output or an error, within a time
// bound and with no panic.
func TestTheSeedsDecodeWithoutAPanic(t *testing.T) {
	t.Parallel()
	for i, s := range seeds(t) {
		start := time.Now()
		io.Copy(io.Discard, io.LimitReader(NewReader(bytes.NewReader(s)), 64<<20))
		if took := time.Since(start); took > time.Second {
			t.Errorf("seed %d took %v", i, took)
		}
	}
}
