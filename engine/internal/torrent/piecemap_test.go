package torrent

import (
	"slices"
	"strings"
	"testing"
)

func TestPieceMapDrawsWhoBroughtEachPiece(t *testing.T) {
	t.Parallel()
	// Four chosen pieces of five: 0 from before this run, 1 by eth, 2 being received by wifi, 3 missing; 4 skipped.
	complete := []bool{true, true, false, false, true}
	partial := []bool{false, false, true, false, false}
	want := []bool{true, true, true, true, false}
	first := []string{"", "eth", "wifi", "", "eth"}
	cells, by, part := pieceMap(complete, partial, want, first)
	// Always mapCells squares, the same size as every other download's: each of the four pieces spans a quarter.
	q := mapCells / 4
	want4 := strings.Repeat("#", q) + strings.Repeat("a", q) + strings.Repeat("1", maxNowSquares) + strings.Repeat(".", q-maxNowSquares) + strings.Repeat(".", q)
	if cells != want4 || !slices.Equal(by, []string{"eth", "wifi"}) || part != strings.Repeat("0-", mapCells) {
		t.Fatalf("got %q %v %q", cells, by, part)
	}
}

func TestPieceMapSquaresHoldSeveralPieces(t *testing.T) {
	t.Parallel()
	n := 4 * mapCells
	complete, partial, want, first := make([]bool, n), make([]bool, n), make([]bool, n), make([]string, n)
	for i := range n {
		want[i] = true
	}
	complete[0], first[0] = true, "eth" // the first square a quarter in: 1 of 384 pieces rounds to no square
	cells, _, part := pieceMap(complete, partial, want, first)
	if len(cells) != mapCells || strings.Trim(cells, ".") != "" || strings.Trim(part, "0-") != "" {
		t.Fatalf("got %q… part %q…", cells[:4], part[:4])
	}
	for i := 4; i < 8; i++ { // the second square whole: it is the one filled
		complete[i], first[i] = true, "eth"
	}
	if cells, _, _ = pieceMap(complete, partial, want, first); cells[:3] != ".#." && cells[:3] != ".a." {
		t.Fatalf("got %q…", cells[:4])
	}
	if c, _, _ := pieceMap(nil, nil, nil, nil); c != "" {
		t.Fatalf("nothing chosen drew %q", c)
	}
}

// A torrent of 128 pieces has 32 squares of two pieces: with exactly those in, it is
// half done, so half the squares fill, not the 32 that hold the pieces.
func TestPieceMapUnevenSquaresFillTheirShare(t *testing.T) {
	t.Parallel()
	n := 128
	complete, partial, want, first := make([]bool, n), make([]bool, n), make([]bool, n), make([]string, n)
	for i := range n {
		want[i] = true
	}
	for k := range mapCells {
		if lo, hi := k*n/mapCells, (k+1)*n/mapCells; hi-lo == 2 {
			complete[lo], complete[lo+1] = true, true
		}
	}
	cells, _, _ := pieceMap(complete, partial, want, first)
	if filled := strings.Count(cells, "#"); filled != mapCells/2 {
		t.Fatalf("%d of %d squares filled for 50%%: %q", filled, len(cells), cells)
	}
}

// A big torrent 8% in, its pieces in all over it as rarest-first leaves them, fills
// about 8% of the squares, and only a few say a piece is arriving.
func TestPieceMapOfABigTorrentShowsItsShare(t *testing.T) {
	t.Parallel()
	n := 5000
	complete, partial, want, first := make([]bool, n), make([]bool, n), make([]bool, n), make([]string, n)
	for i := range n {
		want[i] = true
		switch {
		case i%25 < 2: // 8%, spread over every square
			complete[i], first[i] = true, "eth"
		case i%25 == 2:
			partial[i], first[i] = true, "eth"
		}
	}
	cells, _, part := pieceMap(complete, partial, want, first)
	filled := strings.Count(cells, "a") + strings.Count(cells, "#")
	if filled < 7 || filled > 9 {
		t.Fatalf("%d of %d squares filled for 8%%: %q", filled, len(cells), cells)
	}
	if now := strings.Count(cells, "0"); now == 0 || now > maxNowSquares {
		t.Fatalf("%d squares arriving now: %q", now, cells)
	}
	if strings.Trim(part, "0-") != "" {
		t.Fatalf("part tints: %q", part)
	}
}
