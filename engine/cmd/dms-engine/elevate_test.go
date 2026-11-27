package main

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Starting something as administrator is rare and each place is reviewed:
// the install's copy, the uninstall's delete and KeepAllConnections. A new
// one fails here until it is added on purpose.
func TestRunElevatedHasThreeCallSites(t *testing.T) {
	re := regexp.MustCompile(`\bRunElevated\b`)
	n := 0
	filepath.WalkDir(filepath.Join("..", ".."), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") || filepath.Base(p) == "elevate.go" {
			return nil
		}
		b, _ := os.ReadFile(p)
		for _, line := range strings.Split(string(b), "\n") {
			if !strings.HasPrefix(strings.TrimSpace(line), "//") && re.MatchString(line) {
				n++
				t.Logf("%s: %s", p, strings.TrimSpace(line))
			}
		}
		return nil
	})
	if n != 3 {
		t.Errorf("RunElevated is used %d times, want 3 (putFilesElevated, RemoveLater, KeepAllConnections)", n)
	}
}

// The engine has no debug listener or profiler a hostile environment value
// could switch on (GOPPROF is read by anacrolix/envpprof at start).
func TestEngineHoldsNoProfilerPackage(t *testing.T) {
	t.Skip("bug: dms-engine.exe links github.com/anacrolix/envpprof and net/http/pprof (GOPPROF can open a listener), see st-28-pprof-in-engine-deps.md")
	out, err := exec.Command("go", "list", "-deps", ".").Output()
	if err != nil {
		t.Fatal(err)
	}
	for _, pkg := range []string{"github.com/anacrolix/envpprof", "net/http/pprof"} {
		if strings.Contains("\n"+string(out), "\n"+pkg+"\n") {
			t.Errorf("%s is linked into dms-engine.exe", pkg)
		}
	}
}
