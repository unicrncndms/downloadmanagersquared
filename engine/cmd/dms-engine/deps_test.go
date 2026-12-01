package main

import (
	"os/exec"
	"strings"
	"testing"
)

// The engine binary links neither of the test-only listeners (the VPN test harness, the interface test harness).
func TestTheEngineDependsOnNoTestHarness(t *testing.T) {
	t.Parallel()
	out, err := exec.Command("go", "list", "-deps", ".").Output()
	if err != nil {
		t.Skipf("go list: %v", err)
	}
	for _, p := range strings.Fields(string(out)) {
		if strings.HasSuffix(p, "vpntest") || strings.HasSuffix(p, "netiftest") {
			t.Errorf("dms-engine depends on %s", p)
		}
	}
}
