package window

import (
	"strings"
	"testing"

	"downloadmanagersquared/engine/internal/install"
)

func TestALinkOpenedOutsideKeepsNoLoginAndOtherSchemesAreNotOpened(t *testing.T) {
	t.Parallel()
	got, ok := outsideURL("https://user:secret@example.com/page?x=1")
	if !ok || got != "https://example.com/page?x=1" || strings.Contains(got, "secret") {
		t.Fatalf("got %q, %v", got, ok)
	}
	for _, bad := range []string{"file:///C:/Windows/system32/calc.exe", `\\host\share`, "javascript:alert(1)", "ftp://h/f", "ms-msdt:/id", "about:blank", "data:text/html,x"} {
		if got, ok := outsideURL(bad); ok {
			t.Errorf("%q would open as %q", bad, got)
		}
	}
}

// The links the app opens on its own carry no query string, so nothing about
// the user or the install goes out in them.
func TestTheLinksTheAppOpensOnItsOwnHaveNoQueryOrLogin(t *testing.T) {
	t.Parallel()
	for _, l := range []string{install.AMOListingURL(), install.ChromiumStoreURL(), "https://github.com/" + install.Repo + "/releases/latest", "https://www.mozilla.org/firefox/new/"} {
		got, ok := outsideURL(l)
		if !ok || got != l || strings.ContainsAny(l, "?@#") {
			t.Errorf("%s: %q, %v", l, got, ok)
		}
	}
}
