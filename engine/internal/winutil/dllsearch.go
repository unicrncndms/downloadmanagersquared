package winutil

import "golang.org/x/sys/windows"

// RestrictDllSearch limits where a DLL loaded by bare name is looked for to the
// exe's own folder and System32, and drops the current folder. Without it a
// WebView2Loader.dll in the current folder or a user-writable PATH folder is
// loaded into the engine. Call it first thing in main.
func RestrictDllSearch() error {
	if err := windows.SetDllDirectory(""); err != nil {
		return err
	}
	return windows.SetDefaultDllDirectories(windows.LOAD_LIBRARY_SEARCH_SYSTEM32 | windows.LOAD_LIBRARY_SEARCH_APPLICATION_DIR)
}
