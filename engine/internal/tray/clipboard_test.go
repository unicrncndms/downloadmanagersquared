package tray

import (
	"strings"
	"testing"

	"downloadmanagersquared/engine/internal/winutil"
)

// The balloon for a clipboard link names the file, never the login; and of the
// clipboard only the links are taken, so nothing else on it reaches the engine
// or its log. (The list and the saved state: engine TestAnHTTPLinksPasswordIsNeitherSavedNorShownReadable.)
func TestAClipboardLinkWithALoginIsNamedWithoutIt(t *testing.T) {
	t.Parallel()
	for _, l := range []string{"https://me:hunter2@files.example/dir/f.iso", "ftp://me:hunter2@files.example/f.iso"} {
		if n := linkName(l); n != "f.iso" || strings.Contains(n, "hunter2") {
			t.Errorf("%s: named %q", l, n)
		}
	}
	text := "my bank password is hunter2 and the iso is\nhttps://me:hunter2@files.example/f.iso please\nnote: 4111 1111 1111 1111"
	got, _ := winutil.Links(text)
	if len(got) != 1 || got[0] != "https://me:hunter2@files.example/f.iso" {
		t.Fatalf("links %v", got)
	}
}
