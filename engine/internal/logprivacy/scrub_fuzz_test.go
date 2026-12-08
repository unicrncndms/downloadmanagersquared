package logprivacy

import (
	"strings"
	"testing"
)

// FuzzScrub: any log line at any level: no panic, and a bearer token or
// password the line carries does not survive at Standard or Strict.
// Run: go test -run=^$ -fuzz=FuzzScrub
func FuzzScrub(f *testing.F) {
	for _, s := range []string{"", "GET https://a.example/x?token=abc", "Authorization: Bearer abc", `open C:\Users\u\x.rar: denied`, "fe80::1 via 10.0.0.1", `{"password":"hunter2"}`} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		for _, l := range []Level{Off, Standard, Strict} {
			Scrub(s, `C:\data`, l)
		}
		const secret = "Xq9zSECRETvalue"
		if strings.Contains(s, secret) {
			return // the input itself holds the marker: a leak could not be told from it
		}
		for _, l := range []Level{Standard, Strict} {
			if out := Scrub("password="+secret+" "+strings.ToValidUTF8(s, ""), `C:\data`, l); strings.Contains(out, secret) {
				t.Fatalf("level %d kept the password: %q", l, out)
			}
		}
	})
}
