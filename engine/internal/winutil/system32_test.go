package winutil

import (
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestSystem32ExeIgnoresSystemRoot(t *testing.T) {
	real, err := windows.GetSystemDirectory()
	if err != nil {
		t.Skip(err)
	}
	t.Setenv("SystemRoot", t.TempDir())
	got := System32Exe(`WindowsPowerShell\v1.0`, "powershell.exe")
	if want := filepath.Join(real, `WindowsPowerShell\v1.0`, "powershell.exe"); !strings.EqualFold(got, want) {
		t.Errorf("got %s, want %s", got, want)
	}
}
