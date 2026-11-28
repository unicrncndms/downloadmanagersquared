package main

import (
	"os/exec"
	"strings"
	"testing"
)

// GOPPROF in the environment must not open a debug listener or write a profile. The real envpprof reads it in init, so go.mod
// replaces it with an empty package (third_party/envpprof); net/http/pprof must not come in some other way.
func TestEngineLinksNoProfiler(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", "-f", "{{.ImportPath}} {{.Dir}}", ".").Output()
	if err != nil {
		t.Skipf("go list: %v", err)
	}
	for _, line := range strings.Split(string(out), "\n") {
		pkg, dir, _ := strings.Cut(strings.TrimSpace(line), " ")
		if pkg == "net/http/pprof" {
			t.Error("dms-engine links net/http/pprof")
		}
		if pkg == "github.com/anacrolix/envpprof" && !strings.Contains(strings.ReplaceAll(dir, `\`, "/"), "third_party/envpprof") {
			t.Errorf("dms-engine links the real envpprof from %s", dir)
		}
	}
}
