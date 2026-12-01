package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"downloadmanagersquared/engine/internal/logprivacy"
)

// A name the user gave an interface ("Home WiFi Robin") is theirs, not the
// adapter's: the report names the adapter.
func TestDiagnosticsLeaveOutAnInterfaceLabelWithAPersonalName(t *testing.T) {
	t.Parallel()
	e := loopbackEngine(t)
	e.mu.Lock()
	if e.settings.Interfaces == nil {
		e.settings.Interfaces = map[string]*IfaceSettings{}
	}
	if e.settings.Interfaces["lo"] == nil {
		e.settings.Interfaces["lo"] = &IfaceSettings{}
	}
	e.settings.Interfaces["lo"].Label = "Home WiFi Robinsson"
	e.mu.Unlock()
	id, err := e.Add(AddRequest{URL: "http://127.0.0.1:1/f.iso"})
	if err != nil {
		t.Fatal(err)
	}
	j, _ := e.get(id)
	j.Start()
	defer logprivacy.Set(logprivacy.Standard)
	deadline := time.Now().Add(5 * time.Second)
	for {
		logprivacy.Set(logprivacy.Standard)
		r, _ := e.Diagnostics(id)
		if strings.Contains(r, "(lo)") || time.Now().After(deadline) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	for _, level := range []logprivacy.Level{logprivacy.Off, logprivacy.Standard, logprivacy.Strict} {
		logprivacy.Set(level)
		r, _ := e.Diagnostics(id)
		if strings.Contains(r, "Robinsson") {
			t.Errorf("level %d: the report has the interface label:\n%s", level, r)
		}
	}
}

// Lines an earlier period wrote unscrubbed (engine.log.old, written at Off)
// are scrubbed when the report copies them.
func TestDiagnosticsScrubTheRotatedLog(t *testing.T) {
	t.Parallel()
	e := loopbackEngine(t)
	id, err := e.Add(AddRequest{URL: "https://files.example/f.iso"})
	if err != nil {
		t.Fatal(err)
	}
	old := "2026/11/21 18:00:00 download " + id + " resolve: Cookie: a=SENTINEL1; b=SENTINEL2 mail SENTINEL3@example.org C:\\Users\\SENTINEL4\\x.iso\n"
	if err := os.WriteFile(filepath.Join(e.dir, "engine.log.old"), []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	defer logprivacy.Set(logprivacy.Standard)
	for _, level := range []logprivacy.Level{logprivacy.Off, logprivacy.Standard, logprivacy.Strict} {
		logprivacy.Set(level)
		r, _ := e.Diagnostics(id)
		for _, s := range []string{"SENTINEL1", "SENTINEL2", "SENTINEL3"} {
			if strings.Contains(r, s) {
				t.Errorf("level %d: the report has %s:\n%s", level, s, r)
			}
		}
		if level != logprivacy.Off && strings.Contains(r, "SENTINEL4") {
			t.Errorf("level %d: the report has the user name of a path:\n%s", level, r)
		}
	}
}
