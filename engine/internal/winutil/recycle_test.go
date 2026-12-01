package winutil

import (
	"os"
	"path/filepath"
	"testing"
)

// A path that names more than one thing (a wildcard, a folder's contents, a drive root)
// is refused, and nothing is moved: the shell operation behind Recycle would take them all.
func TestRecycleRefusesWhatIsNotOneFileOrFolder(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	keep := filepath.Join(dir, "keep.txt")
	os.WriteFile(keep, []byte("x"), 0o644)
	for _, p := range []string{filepath.Join(dir, "*"), filepath.Join(dir, "*.txt"), filepath.Join(dir, "k?ep.txt"), dir + `\`, `C:\`, `C:`, filepath.VolumeName(dir) + `\`} {
		if err := Recycle(p); err == nil {
			t.Errorf("Recycle(%q) went ahead", p)
		}
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("a file was moved: %v", err)
	}
}
