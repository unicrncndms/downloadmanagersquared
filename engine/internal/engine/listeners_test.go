package engine

import (
	"fmt"
	"os"
	"os/exec"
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
	t.Skip("bug: no state is set aside after an unclean stop, so a state that panics on load or resume loops; needs a decision, see st-30-crash-loop-state.md")
}
