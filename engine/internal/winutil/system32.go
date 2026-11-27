package winutil

import (
	"path/filepath"

	"golang.org/x/sys/windows"
)

// System32Exe is the path of a program in the Windows system folder, for a
// start as administrator. It asks Windows, not the SystemRoot environment value,
// which any program of the user can change for the next logon.
func System32Exe(name ...string) string {
	dir, err := windows.GetSystemDirectory()
	if err != nil {
		dir = `C:\Windows\System32`
	}
	return filepath.Join(append([]string{dir}, name...)...)
}

// explorerExe is Explorer by its absolute path: a bare name is looked up in
// the folders of PATH.
func explorerExe() string {
	dir, err := windows.GetWindowsDirectory()
	if err != nil {
		dir = `C:\Windows`
	}
	return filepath.Join(dir, "explorer.exe")
}
