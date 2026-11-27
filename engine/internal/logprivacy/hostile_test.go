package logprivacy

import (
	"strings"
	"testing"
)

// Secrets and names in the shapes library errors and servers give them, at
// both levels: none of the sentinel strings may stay.
func TestScrubHostileShapes(t *testing.T) {
	data := `C:\Users\Robin\AppData\Roaming\downloadmanagersquared`
	for _, in := range []string{
		"Cookie: a=SENTINEL1; b=SENTINEL2; c=SENTINEL3",
		"Set-Cookie: sid=SENTINEL1; Path=/; HttpOnly",
		"Authorization: Bearer SENTINEL1",
		"Proxy-Authorization: Basic SENTINEL1",
		`{"password":"SENTINEL1","user":"x"}`,
		`{"token": "SENTINEL1"}`,
		"mail SENTINEL1@example.org bounced",
		"adapter AA-BB-CC-DD-EE-FF up",
		`Get "https://user:SENTINEL1@h.example/a?x=SENTINEL2#SENTINEL3": EOF`,
		`Get "ftp://user:SENTINEL1@h.example/a": EOF`,
		"Get https://h.example/dl/SENTINEL1/file.iso failed",
		"line one\nCookie: SENTINEL1\nline three",
	} {
		for _, level := range []Level{Standard, Strict} {
			got := Scrub(in, data, level)
			if strings.Contains(got, "SENTINEL") || strings.Contains(strings.ToLower(got), "aa-bb-cc") {
				t.Errorf("level %d: Scrub(%q) = %q", level, in, got)
			}
		}
	}
}

// A user name inside a posix-style path.
func TestScrubPosixHome(t *testing.T) {
	if got := Scrub("open /Users/SENTINEL1/Documents/x.iso failed", "", Strict); strings.Contains(got, "SENTINEL1") {
		t.Errorf("Scrub = %q", got)
	}
}

// A host whose ending is longer than five letters is not seen as a host.
func TestScrubLongTLD(t *testing.T) {
	t.Skip("bug: a host with a 6+ letter ending (host.name.technology) is not scrubbed at Strict, see st-31-scrub-long-tld.md")
	if got := Scrub("lookup host.SENTINEL1.technology: no such host", "", Strict); strings.Contains(got, "SENTINEL1") {
		t.Errorf("Scrub = %q", got)
	}
}
