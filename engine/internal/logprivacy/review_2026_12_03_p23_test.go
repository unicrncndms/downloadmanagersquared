package logprivacy

import "testing"

// TestReview01UnicodeDataPathKeepsFileName: a data folder whose name holds a
// letter that lower-cases to fewer bytes (Kelvin sign) must not eat the
// filename after %DATA%\.
func TestReview01UnicodeDataPathKeepsFileName(t *testing.T) {
	data := "C:\\\u212a" // C:\<Kelvin sign>
	for _, l := range []Level{Standard, Strict} {
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("level %d panicked: %v", l, r)
				}
			}()
			in := `saving C:\k\settings.json: denied`
			if got, want := Scrub(in, data, l), `saving %DATA%\settings.json: denied`; got != want {
				t.Errorf("level %d: got %q, want %q", l, got, want)
			}
			short := `C:\k\a`
			if got, want := Scrub(short, data, l), `%DATA%\a`; got != want {
				t.Errorf("level %d short: got %q, want %q", l, got, want)
			}
		}()
	}
}
