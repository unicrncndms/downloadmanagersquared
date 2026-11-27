package install

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func junction(t *testing.T, link, target string) {
	t.Helper()
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Skipf("no junction: %v %s", err, out)
	}
}

// PutFiles runs as administrator: a junction in place of the folder must not
// make it write into the junction's target.
func TestPutFilesRefusesAJunctionAsTheFolder(t *testing.T) {
	base := t.TempDir()
	target := filepath.Join(base, "elsewhere")
	os.Mkdir(target, 0o755)
	link := filepath.Join(base, Name)
	junction(t, link, target)
	l := Layout{Dir: link}
	if err := l.PutFiles(release(t, "v1")); err == nil {
		t.Error("PutFiles accepted a junction")
	}
	if entries, _ := os.ReadDir(target); len(entries) != 0 {
		t.Errorf("files were written through the junction: %v", entries)
	}
}

// A junction named like a file set aside by an update is removed as a link:
// what it points at stays.
func TestPutFilesDoesNotFollowAJunctionNamedLikeAnOldFile(t *testing.T) {
	l := testLayout(t)
	os.MkdirAll(l.Dir, 0o755)
	target := t.TempDir()
	keep := filepath.Join(target, "keep.txt")
	os.WriteFile(keep, []byte("keep"), 0o644)
	junction(t, filepath.Join(l.Dir, "dms-engine.exe.old-1"), target)
	if err := l.PutFiles(release(t, "v1")); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(keep); string(b) != "keep" {
		t.Errorf("the junction's target changed: %q", b)
	}
}
