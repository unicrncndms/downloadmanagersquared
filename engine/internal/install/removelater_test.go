package install

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestRemoveLaterElevatedRefusesAJunction(t *testing.T) {
	base := t.TempDir()
	target := filepath.Join(base, "elsewhere")
	os.Mkdir(target, 0o755)
	link := filepath.Join(base, Name)
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Skipf("no junction: %v %s", err, out)
	}
	oldW, oldR := canWrite, runElevated
	canWrite, runElevated = func(string) bool { return false }, func(string, string, bool) (uint32, error) {
		t.Error("elevated a delete through a junction")
		return 0, nil
	}
	t.Cleanup(func() { canWrite, runElevated = oldW, oldR })
	if err := (Layout{Dir: link}).RemoveLater(); err == nil {
		t.Error("RemoveLater accepted a junction")
	}
}

func TestRemoveLaterElevatedAcceptsAPlainFolder(t *testing.T) {
	dir := filepath.Join(t.TempDir(), Name)
	os.Mkdir(dir, 0o755)
	var got string
	oldW, oldR := canWrite, runElevated
	canWrite, runElevated = func(string) bool { return false }, func(_, params string, _ bool) (uint32, error) {
		got = params
		return 0, nil
	}
	t.Cleanup(func() { canWrite, runElevated = oldW, oldR })
	if err := (Layout{Dir: dir}).RemoveLater(); err != nil || got == "" {
		t.Errorf("err %v, elevated params %q", err, got)
	}
}

// A folder named by its 8.3 short name (GitHub's runners have RUNNER~1 in
// %TEMP%) is the folder itself, not a link.
func TestRemoveLaterElevatedAcceptsAShortName(t *testing.T) {
	dir := filepath.Join(t.TempDir(), Name)
	os.Mkdir(dir, 0o755)
	u, _ := windows.UTF16PtrFromString(filepath.Dir(dir)) // the parent only: the install folder keeps its name
	buf := make([]uint16, windows.MAX_PATH)
	n, err := windows.GetShortPathName(u, &buf[0], uint32(len(buf)))
	short := filepath.Join(windows.UTF16ToString(buf[:n]), Name)
	if err != nil || strings.EqualFold(short, dir) {
		t.Skip("no 8.3 names on this drive")
	}
	var got string
	oldW, oldR := canWrite, runElevated
	canWrite, runElevated = func(string) bool { return false }, func(_, params string, _ bool) (uint32, error) {
		got = params
		return 0, nil
	}
	t.Cleanup(func() { canWrite, runElevated = oldW, oldR })
	if err := (Layout{Dir: short}).RemoveLater(); err != nil || got == "" {
		t.Errorf("%s: err %v, elevated params %q", short, err, got)
	}
}
