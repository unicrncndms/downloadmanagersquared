package winutil

import (
	"strings"
	"testing"
)

func TestLinksSkipsWordsWithControlCharacters(t *testing.T) {
	got := Links("http://a.example/x\x00y https://b.example/ok http://c.example/\x1b[31m")
	if len(got) != 1 || got[0] != "https://b.example/ok" {
		t.Fatalf("Links = %q, want only the clean one", got)
	}
}

// A clipboard of 10^5 links or one 5 MB link is read in one pass, at once. How many of them the engine
// adds is the engine's call (no cap today: pinned in the report of security-testing/30).
func TestLinksOfAHugeClipboardIsFast(t *testing.T) {
	text := strings.Repeat("https://a.example/f.zip ", 100000) + "https://b.example/" + strings.Repeat("a", 5<<20)
	if got := Links(text); len(got) != 100001 {
		t.Fatalf("%d links", len(got))
	}
}
