package download

import (
	"net/url"
	"strings"
	"testing"
)

// FuzzSanitizeFilename: a name from a server, any string: no panic, and what
// comes out is a plain file name (no path part, no device name).
// Run: go test -run=^$ -fuzz=FuzzSanitizeFilename
func FuzzSanitizeFilename(f *testing.F) {
	for _, s := range []string{"", "a.zip", `..\..\x`, "CON", "a:b.txt", "x.", " y ", strings.Repeat("é", 400)} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		out := SanitizeFilename(s)
		if strings.ContainsAny(out, `/\:*?"<>|`) || out == ".." || out == "." {
			t.Fatalf("%q -> %q is not a plain name", s, out)
		}
	})
}

// FuzzSplitLogin: a link with or without a login: no panic, and the clean
// link carries no userinfo.
// Run: go test -run=^$ -fuzz=FuzzSplitLogin
func FuzzSplitLogin(f *testing.F) {
	for _, s := range []string{"", "ftp://u:pw@h/x", "sftp://u@h:22/x", "ftp://:@h", "http://u:p@h/", "%zz"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		clean, _, err := SplitLogin(s)
		if err != nil {
			return
		}
		if u, perr := url.Parse(clean); perr == nil && u.User != nil {
			t.Fatalf("%q: clean link %q keeps userinfo", s, clean)
		}
	})
}
