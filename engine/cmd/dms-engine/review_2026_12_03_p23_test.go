package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"downloadmanagersquared/engine/internal/logprivacy"
)

// rwLine is a log package line: the 27-byte stamp, then the text.
func rwLine(s string) []byte { return []byte("2026/11/11 21:44:58.915655 " + s + "\n") }

// An engine.log.old held open without delete sharing makes the rotation
// rename fail; the log must still stay bounded.
func TestReview62LogRotationBlockedStaysBounded(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "engine.log")
	old, err := os.Create(path + ".old")
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close() // Go opens without FILE_SHARE_DELETE: the rename onto it fails
	l := &logFile{path: path, max: 1000, data: dir}
	if err := l.open(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if l.f != nil {
			l.f.Close()
		}
	}()
	for i := range 300 {
		l.Write(rwLine(fmt.Sprintf("record %04d %s", i, strings.Repeat("x", 80))))
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Size() > 4*l.max {
		t.Fatalf("engine.log grew to %d bytes with max %d: rotation failed and the log was not bounded", fi.Size(), l.max)
	}
}

// A repeat summary must follow the privacy level in force when it is written.
func TestReview70RepeatSummaryUsesCurrentPrivacy(t *testing.T) {
	dir := t.TempDir()
	lvl := logprivacy.Off
	l := &logFile{path: filepath.Join(dir, "engine.log"), max: 1 << 20, data: dir, level: func() logprivacy.Level { return lvl }}
	if err := l.open(); err != nil {
		t.Fatal(err)
	}
	defer l.f.Close()
	now := time.Now()
	l.now = func() time.Time { return now }
	msg := `download ab: rename F:\x\My.Movie.mkv.dms.part F:\x\My.Movie.mkv: denied`
	l.Write(rwLine(msg))
	l.Write(rwLine(msg))
	lvl = logprivacy.Standard
	now = now.Add(2 * time.Minute)
	l.Write(rwLine("other: line"))
	b, _ := os.ReadFile(l.path)
	got := string(b)
	var summary string
	for _, ln := range strings.Split(got, "\n") {
		if strings.Contains(ln, "(repeated") {
			summary = ln
		}
	}
	if summary == "" {
		t.Fatalf("no summary written:\n%s", got)
	}
	if strings.Contains(summary, "Movie") {
		t.Fatalf("summary written after privacy was raised still holds the private name: %s", summary)
	}
}
