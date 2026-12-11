// Package deps pins what the two release programs are built from: the module
// and version of every package that goes into dms-engine.exe and dms-host.exe
// (modules.txt), so a dependency bump, a new dependency, or a test helper that
// gets into a binary shows up as a diff in review and as a failing test here.
//
// After a change you meant: go test ./deps -update
package deps

import (
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "rewrite modules.txt from go list")

const listFormat = `{{with .Module}}{{.Path}} {{.Version}}{{if .Replace}} => {{.Replace.Path}} {{.Replace.Version}}{{end}}{{end}}`

// built is the module list of the release programs, as build.ps1 builds them
// (Windows, no build tags), one "path version" per line, sorted.
func built(t *testing.T) string {
	t.Helper()
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go tool on PATH")
	}
	cmd := exec.Command(goBin, "list", "-deps", "-f", listFormat, "../cmd/dms-engine", "../cmd/dms-host")
	cmd.Env = append(os.Environ(), "GOOS=windows", "GOARCH=amd64", "CGO_ENABLED=0") // as build.ps1 builds, also under the race job's cgo
	out, err := cmd.Output()
	if err != nil {
		t.Skipf("go list: %v (modules not downloaded?)", err)
	}
	seen := map[string]bool{}
	var lines []string
	for _, l := range strings.Split(string(out), "\n") {
		if l = strings.TrimSpace(l); l != "" && !seen[l] {
			seen[l] = true
			lines = append(lines, l)
		}
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n") + "\n"
}

func TestTheReleaseProgramsAreBuiltFromThePinnedModules(t *testing.T) {
	t.Parallel()
	got := built(t)
	if *update {
		if err := os.WriteFile("modules.txt", []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile("modules.txt")
	if err != nil {
		t.Fatal(err)
	}
	if got != strings.ReplaceAll(string(want), "\r\n", "\n") {
		g, w := strings.Split(got, "\n"), strings.Split(strings.ReplaceAll(string(want), "\r\n", "\n"), "\n")
		in := func(list []string) map[string]bool {
			m := map[string]bool{}
			for _, l := range list {
				m[l] = true
			}
			return m
		}
		gm, wm := in(g), in(w)
		for _, l := range g {
			if !wm[l] {
				t.Errorf("in the binaries, not in modules.txt: %s", l)
			}
		}
		for _, l := range w {
			if !gm[l] {
				t.Errorf("in modules.txt, not in the binaries: %s", l)
			}
		}
		t.Fatal("the modules in the release programs changed: review, then go test ./deps -update")
	}
}

// The one replace allowed: envpprof swapped for the in-repo empty stub, so no
// GOPPROF debug listener is linked (cmd/dms-engine/pprof_test.go).
const envpprofStub = "github.com/anacrolix/envpprof v1.4.0 => ./third_party/envpprof"

// The stub must stay empty: a package clause, no imports, no code.
func TestTheEnvpprofStubIsEmpty(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile(filepath.Join("..", "third_party", "envpprof", "envpprof.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "//") && l != "package envpprof" {
			t.Errorf("the envpprof stub has code: %q", l)
		}
	}
	// Its code, its go.mod, and the licence file the licence check in CI reads.
	files, _ := filepath.Glob(filepath.Join("..", "third_party", "envpprof", "*"))
	var names []string
	for _, f := range files {
		names = append(names, filepath.Base(f))
	}
	if strings.Join(names, " ") != "LICENSE envpprof.go go.mod" {
		t.Errorf("the envpprof stub has other files: %v", names)
	}
}

// No replace directive swaps a module for another path or a local folder, and
// every module in the binaries has a version.
func TestNoModuleIsReplacedOrUnversioned(t *testing.T) {
	t.Parallel()
	for _, l := range strings.Split(built(t), "\n") {
		f := strings.Fields(l)
		if len(f) == 0 {
			continue
		}
		if strings.Contains(l, "=>") && strings.TrimSpace(l) != envpprofStub {
			t.Errorf("replaced: %s", l)
		}
		if len(f) < 2 && f[0] != "downloadmanagersquared/engine" {
			t.Errorf("no version: %s", l)
		}
	}
}
