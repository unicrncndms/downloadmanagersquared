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
	t.Parallel()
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
	t.Parallel()
	// go.mod replaces envpprof with an empty package (third_party/envpprof), so the real one is not linked.
	out, err := exec.Command("go", "list", "-deps", "-f", "{{.ImportPath}} {{.Dir}}", ".").Output()
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(out), "\n") {
		pkg, dir, _ := strings.Cut(strings.TrimSpace(line), " ")
		if pkg == "net/http/pprof" {
			t.Error("net/http/pprof is linked into dms-engine.exe")
		}
		if pkg == "github.com/anacrolix/envpprof" && !strings.Contains(strings.ReplaceAll(dir, `\`, "/"), "third_party/envpprof") {
			t.Errorf("the real envpprof is linked into dms-engine.exe from %s", dir)
		}
	}
}
