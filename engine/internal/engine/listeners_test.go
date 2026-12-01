package engine

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The engine in this test listens on no wildcard address: a LAN neighbour could not reach it.
// (The real socket list with a torrent on a second adapter is a manual check on the VM.)
func TestTheEngineListensOnNoWildcardAddress(t *testing.T) {
	t.Parallel()
	e := openTemp(t)
	e.Add(AddRequest{URL: testMagnet, VPN: "off"})
	out, err := exec.Command("netstat", "-ano", "-p", "tcp").Output()
	if err != nil {
		t.Skipf("netstat: %v", err)
	}
	pid := fmt.Sprint(os.Getpid())
	for _, l := range strings.Split(string(out), "\n") {
		f := strings.Fields(l)
		if len(f) >= 5 && f[3] == "LISTENING" && f[4] == pid && (strings.HasPrefix(f[1], "0.0.0.0:") || strings.HasPrefix(f[1], "[::]:")) {
			t.Errorf("listening on a wildcard address: %s", strings.TrimSpace(l))
		}
	}
}

// A state that crashes the engine on load would crash it again at every start. The marker
// says the last start did not end cleanly; nothing sets the state aside on it yet.
// After a crash in the resume window, the first entry that started is set aside;
// after a clean stop, or with no record, nothing is.
func TestACrashSoonAfterStartSetsAsideTheFirstToResume(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "torrents"), 0o755)
	os.WriteFile(filepath.Join(dir, "torrents", "t1.json"), []byte(`{"id":"t1"}`), 0o600)
	rec := filepath.Join(dir, resumingFile)
	os.WriteFile(rec, []byte("torrents/t1\ndownloads/d2"), 0o600)
	if id := setAsideResumed(dir, false); id != "" {
		t.Fatalf("clean stop set aside %q", id)
	}
	if _, err := os.Stat(rec); err == nil {
		t.Fatal("record kept after a clean stop")
	}
	os.WriteFile(rec, []byte("torrents/t1\ndownloads/d2"), 0o600)
	if id := setAsideResumed(dir, true); id != "t1" {
		t.Fatalf("set aside %q", id)
	}
	if _, err := os.Stat(filepath.Join(dir, "torrents", "t1.json.broken")); err != nil {
		t.Fatalf("not set aside: %v", err)
	}
	if id := setAsideResumed(dir, true); id != "" {
		t.Fatalf("told twice: %q", id)
	}
}

// Only a crash trace in the last run's part of crash.log counts as a crash: a
// power cut or a Windows shutdown leaves none.
func TestCrashedLastRunReadsTheLastRunsTrace(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	log := func(s string) { os.WriteFile(filepath.Join(dir, "crash.log"), []byte(s), 0o644) }
	mark := func(n int) string {
		return "\n=== engine started 2026-12-01T10:0" + string(rune('0'+n)) + ":00+01:00\n"
	}
	if crashedLastRun(dir) {
		t.Error("no crash.log is a crash")
	}
	log(mark(1) + mark(2))
	if crashedLastRun(dir) {
		t.Error("an empty last run is a crash")
	}
	log(mark(1) + "fatal error: old\n" + mark(2) + mark(3))
	if crashedLastRun(dir) {
		t.Error("an older run's trace is blamed on the last run")
	}
	log(mark(1) + mark(2) + "panic: boom\n\ngoroutine 1 [running]:\n" + mark(3))
	if !crashedLastRun(dir) {
		t.Error("the last run's trace is not seen")
	}
	// crash.log went over its cap at this start: the last run's part is the end of crash.log.old.
	os.WriteFile(filepath.Join(dir, "crash.log.old"), []byte(mark(1)+mark(2)+"panic: boom\n"), 0o644)
	log(mark(3))
	if !crashedLastRun(dir) {
		t.Error("the trace in crash.log.old is not seen")
	}
	os.Remove(filepath.Join(dir, "crash.log"))
	if crashedLastRun(dir) {
		t.Error("with no crash.log, an old crash.log.old is blamed")
	}
}

func TestACrashLoopIsBrokenAfterTheFirstCrash(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "downloads"), 0o755)
	bad := filepath.Join(dir, "downloads", "d1.json")
	os.WriteFile(bad, []byte(`{"id":"d1"}`), 0o600)
	markLoading(dir, "downloads", "d1") // as a crash during its load leaves it
	if id := setAsideCrashed(dir); id != "d1" {
		t.Fatalf("set aside %q", id)
	}
	if _, err := os.Stat(bad + ".broken"); err != nil {
		t.Fatalf("not set aside: %v", err)
	}
	if id := setAsideCrashed(dir); id != "" {
		t.Fatalf("told twice: %q", id)
	}
	markLoading(dir, "downloads", "../x")
	if id := setAsideCrashed(dir); id != "" {
		t.Fatalf("a path in the marker was used: %q", id)
	}
}
