package torrent

import "slices"

// mapCells is how many squares the pages draw a download in, as for an HTTP
// download (download's fileMap).
const mapCells = 96

// maxNowSquares is how many squares at most say a piece is arriving now: a big
// torrent receives pieces all over it, and a few are enough to show it moves.
const maxNowSquares = 6

// pieceMap is a torrent's chosen pieces as squares, in the format of an HTTP
// download's map (download.Summary Map, MapBy, MapPart), for the pages' grid:
// '#' on disk from before this run, a letter on disk and first received by
// line by[letter], a digit where a piece of the square is being received now
// by line by[digit], '.' not shown as in. complete, partial and first are per
// piece (first: the line ID that first received blocks of it, "" for none);
// want marks the chosen pieces. All "" when none is chosen.
//
// A torrent fetches its pieces in any order, so on a big one nearly every
// square holds a few: drawn as they are, 8% in looks half done. So as many
// squares are filled as the share of pieces in says, the fullest first, and
// part (the HTTP map's tenths) stays empty: "0-" for each square.
func pieceMap(complete, partial, want []bool, first []string) (cells string, by []string, part string) {
	var w []int
	for i, ok := range want {
		if ok && i < len(complete) {
			w = append(w, i)
		}
	}
	if len(w) == 0 {
		return "", nil, ""
	}
	n := mapCells // always: the pages size a square by how many there are, so every download gets the same
	// by's place for a line, or -1 once ten are taken (a digit each).
	place := func(id string) int {
		if id == "" {
			return -1
		}
		k := slices.Index(by, id)
		if k < 0 && len(by) < 10 {
			by, k = append(by, id), len(by)
		}
		return k
	}
	who := func(i int) string {
		if i < len(first) {
			return first[i]
		}
		return ""
	}
	type square struct {
		done, size int
		now        string // a line receiving one of its pieces, "" for none
		most       string // the line that brought most of its pieces in this run
		mostN      int
	}
	sq := make([]square, n)
	total := 0 // pieces in, each once: a piece spanning several squares counts in each of them
	for _, i := range w {
		if complete[i] {
			total++
		}
	}
	for k := range n {
		ps := w[k*len(w)/n : max((k+1)*len(w)/n, k*len(w)/n+1)] // fewer pieces than squares: a piece spans several
		s := square{size: len(ps)}
		count := map[string]int{}
		nowSet := false
		for _, i := range ps {
			switch {
			case complete[i]:
				s.done++
				count[who(i)]++
			case partial[i] && !nowSet:
				s.now, nowSet = who(i), true
			}
		}
		for id, m := range count {
			if id != "" && (m > s.mostN || m == s.mostN && id < s.most) {
				s.most, s.mostN = id, m
			}
		}
		sq[k] = s
	}
	// The squares to fill: the share of pieces in, rounded, fullest first (left first on a tie).
	// Squares hold one or two pieces each, so the pieces in may sit in fewer squares than their
	// share: the rest of the share is filled with the next squares even with none of theirs in.
	fill := make([]bool, n)
	order := make([]int, n)
	for k := range order {
		order[k] = k
	}
	slices.SortStableFunc(order, func(a, b int) int { return sq[b].done*sq[a].size - sq[a].done*sq[b].size })
	budget := (total*n + len(w)/2) / len(w)
	for _, k := range order[:budget] {
		fill[k] = true
	}
	c := make([]byte, n)
	p := make([]byte, 0, 2*n)
	nowShown := 0
	for k, s := range sq {
		switch {
		case fill[k]:
			c[k] = '#'
			if l := place(s.most); l >= 0 && s.mostN*2 >= s.done {
				c[k] = byte('a' + l)
			}
		case s.now != "" && nowShown < maxNowSquares:
			if l := place(s.now); l >= 0 {
				c[k], nowShown = byte('0'+l), nowShown+1
			} else {
				c[k] = '.'
			}
		default:
			c[k] = '.'
		}
		p = append(p, '0', '-')
	}
	return string(c), by, string(p)
}
