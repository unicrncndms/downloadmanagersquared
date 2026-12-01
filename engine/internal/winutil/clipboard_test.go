package winutil

import (
	"slices"
	"strings"
	"testing"
)

func TestLinksFindsWebMagnetAndFileTransferLinks(t *testing.T) {
	t.Parallel()
	text := "see https://a.example/f.zip and\r\nMAGNET:?xt=urn:btih:abc, http:// ftp://x/y sftp://h/z ftps://h/w notes http://b.example/g"
	want := []string{"https://a.example/f.zip", "MAGNET:?xt=urn:btih:abc,", "ftp://x/y", "sftp://h/z", "ftps://h/w", "http://b.example/g"}
	if got, _ := Links(text); !slices.Equal(got, want) {
		t.Errorf("Links = %q, want %q", got, want)
	}
	if got, _ := Links("nothing here"); len(got) != 0 {
		t.Errorf("Links of plain text = %q, want none", got)
	}
}

func TestLinksCapsTheCountAndTheLengthAndCountsTheSkipped(t *testing.T) {
	t.Parallel()
	text := strings.Repeat("http://a.example/x ", MaxClipboardLinks+5) + "http://a.example/" + strings.Repeat("y", MaxLinkLen)
	got, skipped := Links(text)
	if len(got) != MaxClipboardLinks || skipped != 6 {
		t.Errorf("got %d links, %d skipped; want %d and 6", len(got), skipped, MaxClipboardLinks)
	}
}

func TestUtf16TextStopsAtNulOrAtTheEnd(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		in   []uint16
		want string
	}{{[]uint16{'a', 'b', 0, 'c'}, "ab"}, {[]uint16{'a', 'b'}, "ab"}, {nil, ""}} {
		if got := utf16Text(c.in); got != c.want {
			t.Errorf("utf16Text(%v) = %q, want %q", c.in, got, c.want)
		}
	}
}
