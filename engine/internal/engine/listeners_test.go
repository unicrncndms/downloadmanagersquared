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
func TestACrashLoopIsBrokenAfterTheFirstCrash(t *testing.T) {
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
