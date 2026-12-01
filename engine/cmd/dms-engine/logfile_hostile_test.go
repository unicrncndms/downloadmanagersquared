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
	t.Parallel()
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

// Earlier crashes' traces are scrubbed at the next start, and a crash.log past the cap becomes crash.log.old.
func TestCrashLogIsScrubbedAndCapped(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "crash.log")
	trace := "panic: GET https://files.example/dl/tok3n/f.iso?token=abc123 failed password=hunter2\n\ngoroutine 1 [running]:\nmain.run(...)\n\tset.go:412 +0x1\n"
	os.WriteFile(path, []byte(trace), 0o644)
	tidyCrashLog(path, dir, logprivacy.Standard, 1<<20)
	b, _ := os.ReadFile(path)
	for _, secret := range []string{"abc123", "hunter2", "tok3n"} {
		if strings.Contains(string(b), secret) {
			t.Errorf("crash.log still has %q:\n%s", secret, b)
		}
	}
	if !strings.Contains(string(b), "files.example") || !strings.Contains(string(b), "set.go:412") || !strings.Contains(string(b), "goroutine 1") {
		t.Errorf("the scrub took out the trace itself:\n%s", b)
	}
	os.WriteFile(path, []byte(strings.Repeat(trace, 100)), 0o644)
	tidyCrashLog(path, dir, logprivacy.Standard, 1000)
	if _, err := os.Stat(path); err == nil {
		t.Error("crash.log past the cap was not rotated")
	}
	old, _ := os.ReadFile(path + ".old")
	if len(old) == 0 || strings.Contains(string(old), "abc123") {
		t.Errorf("crash.log.old: %d bytes, still has the token: %v", len(old), strings.Contains(string(old), "abc123"))
	}
}
