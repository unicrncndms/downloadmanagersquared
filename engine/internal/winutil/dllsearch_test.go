package winutil

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestRestrictDllSearchSkipsTheCurrentFolderAndPath(t *testing.T) {
	sys, err := windows.GetSystemDirectory()
	if err != nil {
		t.Skip(err)
	}
	b, err := os.ReadFile(filepath.Join(sys, "winmm.dll")) // a real DLL under the name the loader uses
	if err != nil {
		t.Skip(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "WebView2Loader.dll"), b, 0o644); err != nil {
		t.Fatal(err)
	}
	wd, _ := os.Getwd()
	t.Cleanup(func() { os.Chdir(wd) })
	os.Chdir(dir)
	t.Setenv("PATH", dir+";"+os.Getenv("PATH"))

	if err := RestrictDllSearch(); err != nil {
		t.Fatal(err)
	}
	if err := windows.NewLazyDLL("WebView2Loader").Load(); err == nil {
		t.Error("WebView2Loader.dll was loaded from the current folder or PATH")
	}
}
