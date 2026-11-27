package install

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestReplaceFailedWriteLeavesTheOldFileIntact(t *testing.T) {
	dst := filepath.Join(t.TempDir(), "dms-engine.exe")
	os.WriteFile(dst, []byte("old"), 0o755)
	err := replace(dst, func(p string) error {
		os.WriteFile(p, []byte("ha"), 0o755) // half of the new file
		return fmt.Errorf("disk full")
	})
	if err == nil {
		t.Fatal("a failed write reported success")
	}
	if b, _ := os.ReadFile(dst); string(b) != "old" {
		t.Errorf("old file is %q after a failed write", b)
	}
	if _, err := os.Stat(dst + ".new"); err == nil {
		t.Error("the half-written .new file was left behind")
	}
}

func TestReplaceSwapsInTheCompleteFile(t *testing.T) {
	dst := filepath.Join(t.TempDir(), "dms-engine.exe")
	os.WriteFile(dst, []byte("old"), 0o755)
	if err := replace(dst, func(p string) error { return os.WriteFile(p, []byte("new"), 0o755) }); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(dst); string(b) != "new" {
		t.Errorf("file is %q, want new", b)
	}
}
