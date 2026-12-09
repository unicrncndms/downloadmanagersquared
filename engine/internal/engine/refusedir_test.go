package engine

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func downloadCount(e *Engine) int {
	e.updateSnapshot(0)
	return len(e.Snapshot().Downloads)
}

func TestCleanDirRefusesDevicePathsAllowsSharesAndDrives(t *testing.T) {
	t.Parallel()
	for _, d := range []string{`\\?\C:\x`, `\\.\pipe\x`, `\\?\UNC\h\s\x`, `//./pipe/x`} {
		if _, err := cleanDir(d); err == nil {
			t.Errorf("cleanDir(%q) passed", d)
		}
	}
	for _, d := range []string{`\\server\share\d`, filepath.Join(t.TempDir(), "d")} {
		if _, err := cleanDir(d); err != nil {
			t.Errorf("cleanDir(%q): %v", d, err)
		}
	}
}

func TestAddRefusesDevicePathDirAndNonFileSource(t *testing.T) {
	t.Parallel()
	e, err := open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	if _, err := e.Add(AddRequest{URL: "https://example.com/a.iso", Dir: `\\.\pipe\x`}); err == nil {
		t.Error("device-path dir passed")
	}
	for _, f := range []string{`\\127.0.0.1\share\a.torrent`, `\\.\pipe\x`, `\\?\C:\a.torrent`, t.TempDir()} {
		if _, err := e.Add(AddRequest{FilePath: f}); err == nil || err.Error() != "that file could not be read" {
			t.Errorf("FilePath %q: %v", f, err)
		}
	}
	if n := downloadCount(e); n != 0 {
		t.Errorf("%d downloads added", n)
	}
}

func TestProtectedFoldersAreRefused(t *testing.T) {
	root := t.TempDir()
	startup := filepath.Join(root, "Startup")
	os.MkdirAll(filepath.Join(startup, "sub"), 0o755)
	old := protectedFolders
	protectedFolders = func() []string { return []string{startup} }
	defer func() { protectedFolders = old }()

	cases := []string{startup, filepath.Join(startup, "sub"), filepath.Join(startup, "new", "deeper"), filepath.Join(root, "x", "..", "STARTUP")}
	link := filepath.Join(root, "link")
	if os.Symlink(startup, link) == nil { // needs a privilege on Windows: skipped when not allowed
		cases = append(cases, link, filepath.Join(link, "sub"))
	}
	e, err := open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	for _, d := range cases {
		if _, err := cleanDir(d); err == nil {
			t.Errorf("cleanDir(%q) passed", d)
		}
		if checkSaveDir(d) == nil {
			t.Errorf("checkSaveDir(%q) passed", d)
		}
		if _, err := e.Add(AddRequest{URL: "https://example.com/a.iso", Dir: d}); err == nil {
			t.Errorf("Add into %q passed", d)
		}
	}
	if n := downloadCount(e); n != 0 {
		t.Errorf("%d downloads added", n)
	}
	if _, err := cleanDir(filepath.Join(root, "Startup2")); err != nil {
		t.Errorf("a sibling with the same prefix: %v", err)
	}
}

// A mapped network drive is not resolved, as a \server\share path is not: a dead
// share would make every saved state's check wait at start.
func TestAMappedDriveIsNotResolved(t *testing.T) {
	if isRemoteDrive(os.TempDir()) {
		t.Skip("the temp folder is on a network drive")
	}
	old := isRemoteDrive
	isRemoteDrive = func(string) bool { return true }
	defer func() { isRemoteDrive = old }()
	oldP := protectedFolders
	protectedFolders = func() []string { return []string{`Z:\Media`} }
	defer func() { protectedFolders = oldP }()
	if err := refuseDir(`Z:\Media\x`); err != nil {
		t.Fatalf("a mapped drive was checked as a local one: %v", err)
	}
}

// A browser's profile folder is refused: an extension or prefs file written
// there would change the browser.
func TestABrowsersProfileFolderIsRefused(t *testing.T) {
	t.Parallel()
	roaming, err := windows.KnownFolderPath(windows.FOLDERID_RoamingAppData, 0)
	if err != nil {
		t.Skip(err)
	}
	local, _ := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0)
	for _, d := range []string{
		filepath.Join(roaming, `Mozilla\Firefox\Profiles\ab12.default-release\extensions`),
		filepath.Join(local, `Google\Chrome\User Data\Default\Extensions`),
		filepath.Join(local, `Microsoft\Edge\User Data`),
	} {
		if _, err := cleanDir(d); err == nil {
			t.Errorf("cleanDir(%q) passed", d)
		}
	}
	if _, err := cleanDir(filepath.Join(roaming, "Mozilla", "Firefox", "Downloads")); err != nil {
		t.Errorf("a folder beside the profiles: %v", err)
	}
}

func TestRPCRejectsProtectedDestinationThroughJunction(t *testing.T) {
	root := t.TempDir()
	protected := filepath.Join(root, "Protected")
	if err := os.Mkdir(protected, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "alias")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, protected).CombinedOutput(); err != nil {
		t.Fatalf("make junction: %v: %s", err, out)
	}
	old := protectedFolders
	protectedFolders = func() []string { return []string{protected} }
	t.Cleanup(func() { protectedFolders = old })

	e, err := open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	dir := filepath.Join(link, "new")
	for method, args := range map[string]string{
		"add":         fmt.Sprintf(`{"url":"https://example.test/a.bin","dir":%q}`, dir),
		"setSettings": fmt.Sprintf(`{"saveDir":%q}`, dir),
	} {
		if _, err := e.Call(nil, method, json.RawMessage(args)); err == nil || !strings.Contains(err.Error(), "downloads cannot go") {
			t.Errorf("%s accepted a protected destination: %v", method, err)
		}
	}
	if _, err := os.Stat(filepath.Join(protected, "new")); !os.IsNotExist(err) {
		t.Fatalf("unexpected filesystem change: %v", err)
	}
}

// \\host\C$\... is checked as C:\...: a name cannot tell this PC from another
// (DNS aliases), so the share route does not skip the protected folders.
func TestALocalAdministrativeShareIsCheckedAsTheDriveItIs(t *testing.T) {
	old := protectedFolders
	protectedFolders = func() []string { return []string{`C:\Users\u\Start Menu\Startup`} }
	defer func() { protectedFolders = old }()
	own, _ := os.Hostname()
	for _, d := range []string{
		`\\localhost\C$\Users\u\Start Menu\Startup`, `\\127.0.0.1\c$\Users\u\Start Menu\Startup\x`,
		`\\` + own + `\C$\Users\u\Start Menu\Startup`, `\\nas.example\C$\Users\u\Start Menu\Startup`,
	} {
		if err := refuseDir(d); err == nil {
			t.Errorf("refuseDir(%q) passed", d)
		}
	}
	for _, d := range []string{`\\localhost\media\Startup`, `\\localhost\C$\Users\u\Documents`, `\\localhost\C$`, `\\localhost\C$\`} {
		if err := refuseDir(d); err != nil {
			t.Errorf("refuseDir(%q) = %v", d, err)
		}
	}
}

// \\host\ADMIN$ is the Windows folder: protected like the folder itself. Other
// hidden shares (a NAS's backup$) are not refused.
func TestTheAdminShareIsTheWindowsFolder(t *testing.T) {
	old := protectedFolders
	win := os.Getenv("SystemRoot")
	protectedFolders = func() []string { return []string{win} }
	defer func() { protectedFolders = old }()
	for _, d := range []string{`\\localhost\ADMIN$\System32`, `\\nas\admin$`, `\\127.0.0.1\Admin$\x\y`} {
		if err := refuseDir(d); err == nil {
			t.Errorf("refuseDir(%q) passed", d)
		}
	}
	for _, d := range []string{`\\nas\backup$\x`, `\\nas\print$`} {
		if err := refuseDir(d); err != nil {
			t.Errorf("refuseDir(%q) = %v", d, err)
		}
	}
}
