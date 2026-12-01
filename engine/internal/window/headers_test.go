package window

import (
	"strings"
	"testing"
)

func TestHTMLPagesGetAPolicyThatBlocksTheNetwork(t *testing.T) {
	t.Parallel()
	h := headers("ui/popup.html")
	for _, want := range []string{"script-src 'self'", "connect-src 'none'"} {
		if !strings.Contains(h, want) {
			t.Errorf("headers lack %q: %s", want, h)
		}
	}
	if strings.Contains(headers("ui/popup.js"), "Content-Security-Policy") {
		t.Error("a script needs no policy of its own")
	}
}
