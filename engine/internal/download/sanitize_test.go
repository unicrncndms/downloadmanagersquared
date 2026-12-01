package download

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSanitizeFilename(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"":                     "",
		" . ":                  "",
		"a:b?.iso":             "a_b_.iso",
		`dir\..\x.zip`:         "dir_.._x.zip",
		"COM5.iso":             "_COM5.iso",
		"CON.tar.gz":           "_CON.tar.gz",
		"lpt9":                 "_lpt9",
		"report.":              "report",
		"COMPUTER.iso":         "COMPUTER.iso",
		"invoice\u202efdp.exe": "invoice_fdp.exe",
	} {
		if got := SanitizeFilename(in); got != want {
			t.Errorf("SanitizeFilename(%q) = %q, want %q", in, got, want)
		}
	}
	// A cut at 200 bytes that lands after a dot or a space leaves neither at the end: Windows drops them.
	for _, tail := range []string{".", " ", ". ."} {
		if got := SanitizeFilename(strings.Repeat("a", 199) + tail + strings.Repeat("b", 30)); strings.HasSuffix(got, ".") || strings.HasSuffix(got, " ") || len(got) > 200 {
			t.Errorf("cut name ends badly: %q", got[len(got)-5:])
		}
	}
	long := SanitizeFilename(strings.Repeat("é", 150) + ".mkv")
	if len(long) > 200 || !utf8.ValidString(long) || !strings.HasSuffix(long, ".mkv") {
		t.Errorf("long name cut to %q (%d bytes)", long, len(long))
	}
}
