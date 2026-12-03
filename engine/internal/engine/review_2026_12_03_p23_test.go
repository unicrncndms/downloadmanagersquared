package engine

import (
	"os"
	"path/filepath"
	"testing"
)

func rwBlock(t *testing.T, path string) {
	t.Helper()
	_ = os.Remove(path)
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestReview13SettingsSaveFailureIsReported(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	e, err := open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	rwBlock(t, filepath.Join(dir, "settings.json"))
	if _, err := e.Call(nil, "setSettings", []byte(`{"speedUnit":"bits"}`)); err == nil {
		t.Fatal("setSettings reported success though settings.json could not be written")
	}
}
