package winutil

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A browser is started with a page, never with an option of its own: the
// refusal comes before anything is started.
func TestOpenBrowserRefusesOptionsAndOddURLs(t *testing.T) {
	t.Parallel()
	for _, u := range []string{"--renderer-cmd-prefix=calc", "-osint", "file:///C:/x", "javascript:alert(1)", "calc.exe", " https://x", `\\server\share`} {
		if err := OpenBrowser(`C:\x\chrome.exe`, u); err == nil {
			t.Errorf("OpenBrowser took %q", u)
		}
	}
	for _, u := range []string{"https://a/b c\"d", "http://a", "about:addons", "chrome://extensions", ""} {
		if u != "" && !pageURL(u) {
			t.Errorf("%q is refused", u)
		}
	}
}

// Only a drive-letter absolute path is started by path.
func TestBrowserLaunchNeverStartsAnOddPathByPath(t *testing.T) {
	t.Parallel()
	for _, exe := range []string{`\\server\share\chrome.exe`, `chrome.exe`, `..\chrome.exe`, `--flag`, `-osint`, `\\?\C:\x\chrome.exe`, `\\.\C:\x\chrome.exe`} {
		if browserLaunch(exe) != launchDefault {
			t.Errorf("browserLaunch(%q) starts it by path", exe)
		}
	}
}

func TestCommandExeOfHostileCommandLines(t *testing.T) {
	t.Parallel()
	for cmd, want := range map[string]string{
		`"C:\x\a.exe" & calc`:                 `C:\x\a.exe`, // quoted: the rest is arguments, never a shell
		`C:\a.exe.d\b\chrome.exe -x`:          `C:\a.exe`,   // not chrome.exe: its name is not a browser's, so it is not listed
		``:                                    "",
		`\\evil\share\chrome.exe "%1"`:        `\\evil\share\chrome.exe`,
		`"\\evil\share\chrome.exe" -url "%1"`: `\\evil\share\chrome.exe`,
	} {
		if got := commandExe(cmd); got != want {
			t.Errorf("commandExe(%q) = %q, want %q", cmd, got, want)
		}
	}
	if isChromiumFamily(commandExe(`C:\a.exe.d\b\chrome.exe -x`)) {
		t.Error("a path with .exe earlier counts as a browser")
	}
	if localAbs(commandExe(`\\evil\share\chrome.exe "%1"`)) {
		t.Error("a UNC browser counts as local")
	}
}

// Explorer is started by absolute path, and a path with a quote is refused.
func TestShowInFolderIsExplorerByAbsolutePath(t *testing.T) {
	t.Parallel()
	if p := explorerExe(); !filepath.IsAbs(p) || !strings.EqualFold(filepath.Base(p), "explorer.exe") {
		t.Errorf("explorerExe() = %q", p)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "explorer.exe"), nil, 0o755); err != nil { // planted in the current folder
		t.Fatal(err)
	}
	if strings.HasPrefix(strings.ToLower(explorerExe()), strings.ToLower(dir)) {
		t.Error("explorer comes from the temp folder")
	}
	if _, err := showCmdLine(filepath.Join(dir, `a" /root,C:\x.bin`)); err == nil {
		t.Error("a path with a quote was passed to Explorer")
	}
}

// KeepAllConnections starts PowerShell from the system folder with a fixed
// command, whatever SystemRoot says.
func TestKeepAllConnectionsCommandIsFixedAndFromSystem32(t *testing.T) {
	var gotExe, gotParams string
	old := runElevated
	runElevated = func(exe, params string, _ bool) (uint32, error) { gotExe, gotParams = exe, params; return 0, nil }
	t.Cleanup(func() { runElevated = old })
	t.Setenv("SystemRoot", t.TempDir())
	t.Setenv("windir", t.TempDir())
	if err := KeepAllConnections(); err != nil {
		t.Fatal(err)
	}
	if gotParams != keepAllCommand || strings.ContainsAny(gotParams, "%") {
		t.Errorf("params %q", gotParams)
	}
	if want := System32Exe(`WindowsPowerShell\v1.0`, "powershell.exe"); gotExe != want {
		t.Errorf("exe %q", gotExe)
	}
}
