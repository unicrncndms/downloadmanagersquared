package logprivacy

import (
	"strings"
	"testing"
)

// A host with a long ending (.technology) is a host too at Strict; Go names (pkg.Type.Method) stay.
func TestStrictScrubsAHostWithALongEnding(t *testing.T) {
	if got := Scrub("lookup host.SENTINEL1.technology: no such host", "", Strict); strings.Contains(got, "SENTINEL1") {
		t.Errorf("Scrub = %q", got)
	}
	for _, in := range []string{"download.Download.Resume: stopped", "engine.Engine.Shutdown done", "retry 1.2.30 ok"} {
		if got := Scrub(in, "", Strict); got != in {
			t.Errorf("Scrub(%q) = %q", in, got)
		}
	}
}
