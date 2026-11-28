package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"downloadmanagersquared/engine/internal/logprivacy"
)

// Earlier crashes' traces are scrubbed at the next start, and a crash.log past the cap becomes crash.log.old.
func TestCrashLogIsScrubbedAndRotatedAtStart(t *testing.T) {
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
