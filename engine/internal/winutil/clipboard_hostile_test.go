package winutil

import (
	"strings"
	"testing"
)

func TestLinksSkipsWordsWithControlCharacters(t *testing.T) {
	t.Parallel()
	got, _ := Links("http://a.example/x\x00y https://b.example/ok http://c.example/\x1b[31m")
	if len(got) != 1 || got[0] != "https://b.example/ok" {
		t.Fatalf("Links = %q, want only the clean one", got)
	}
}

// A clipboard of 10^5 links or one 5 MB link is read in one pass, at once, and only the first
// MaxClipboardLinks come out; the 5 MB link and the rest are counted as skipped.
func TestLinksOfAHugeClipboardIsFast(t *testing.T) {
	t.Parallel()
	text := strings.Repeat("https://a.example/f.zip ", 100000) + "https://b.example/" + strings.Repeat("a", 5<<20)
	if got, skipped := Links(text); len(got) != MaxClipboardLinks || skipped != 100001-MaxClipboardLinks {
		t.Fatalf("%d links, %d skipped", len(got), skipped)
	}
}
