package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"downloadmanagersquared/engine/internal/logprivacy"
)

// A CR or LF inside a message (a header, a Metalink value, the extension's
// text) cannot start a line of its own, so a fake line with a stamp or a
// secret pattern cannot be forged.
func TestALogRecordStaysOneLine(t *testing.T) {
	l := &logFile{path: filepath.Join(t.TempDir(), "engine.log"), max: 1 << 20, level: func() logprivacy.Level { return logprivacy.Standard }}
	if err := l.open(); err != nil {
		t.Fatal(err)
	}
	defer l.f.Close()
	in := "2026/11/11 21:44:58.915655 resolve failed: boom\r\n2026/11/11 21:44:59.000000 download ab: password=SENTINEL1\nCookie: SENTINEL2\n"
	if n, err := l.Write([]byte(in)); err != nil || n != len(in) {
		t.Fatalf("Write = %d, %v", n, err)
	}
	b, _ := os.ReadFile(l.path)
	if lines := strings.Split(strings.TrimSuffix(string(b), "\n"), "\n"); len(lines) != 1 {
		t.Errorf("one record made %d lines:\n%s", len(lines), b)
	}
	if strings.Contains(string(b), "SENTINEL") {
		t.Errorf("a secret is in the log:\n%s", b)
	}
}

// crash.log takes Go's crash traces: they are not scrubbed, have no size cap
// and nothing scrubs them when diagnostics read them (ADR 0014 accepts the
// first; the others are open).
func TestCrashLogIsScrubbedAndCapped(t *testing.T) {
	t.Skip("bug: crash.log is neither scrubbed, capped nor rotated, and a panic value may hold a URL with ?token=, see st-31-crash-log.md")
}
