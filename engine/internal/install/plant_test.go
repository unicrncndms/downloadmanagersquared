package install

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows/registry"
)

// The folder comes from a registry value or the --put-files argument: only a
// plain local absolute path is an install folder.
func TestCheckDirRefusesWhatIsNotAPlainLocalFolder(t *testing.T) {
	for _, d := range []string{``, `downloadmanagersquared`, `.\x`, `\x`, `C:x`, `\\server\share\dms`, `\\?\C:\dms`, `\\.\C:\dms`,
		`C:\Users\x\DMS²\..`, `C:\a\..\Windows`} {
		if CheckDir(d) == nil {
			t.Errorf("CheckDir accepted %q", d)
		}
	}
	for _, d := range []string{`C:\Program Files\downloadmanagersquared`, `D:\Apps\dms`, `c:\x`} {
		if err := CheckDir(d); err != nil {
			t.Errorf("CheckDir refused %q: %v", d, err)
		}
	}
}

func TestFindRefusesAUNCOrRelativeInstallLocation(t *testing.T) {
	l := testLayout(t)
	rel := t.TempDir()
	wd, _ := os.Getwd()
	t.Cleanup(func() { os.Chdir(wd) })
	os.Chdir(filepath.Dir(rel))
	os.WriteFile(filepath.Join(rel, "dms-engine.exe"), []byte("x"), 0o755)
	for _, loc := range []string{filepath.Base(rel), `\\localhost\c$\Windows`} {
		k, _, err := registry.CreateKey(registry.CURRENT_USER, l.UninstallKey, registry.SET_VALUE)
		if err != nil {
			t.Fatal(err)
		}
		k.SetStringValue("InstallLocation", loc)
		k.Close()
		if _, ok := l.Find(); ok {
			t.Errorf("Find took InstallLocation %q", loc)
		}
	}
}

func TestInstallRefusesARelativeFolder(t *testing.T) {
	l := testLayout(t)
	l.Dir = `downloadmanagersquared`
	if err := l.Install(release(t, "v1"), "0.3.0", &Options{}); err == nil {
		t.Error("Install accepted a relative folder")
	}
}

// RemoveLater's guard sits behind CanWrite: with it forced false, a registry
// value that names another folder never gets an elevated delete.
func TestRemoveLaterNeverElevatesForAFolderThatIsNotTheInstall(t *testing.T) {
	oldW, oldR := canWrite, runElevated
	canWrite, runElevated = func(string) bool { return false }, func(string, string, bool) (uint32, error) {
		t.Error("elevated a delete for a folder that is not the install")
		return 0, nil
	}
	t.Cleanup(func() { canWrite, runElevated = oldW, oldR })
	for _, d := range []string{`C:\Windows`, `C:\`, `C:\Users\x\DMS²\..`, `C:\Temp\%TEMP%\` + Name, `C:\x"y\` + Name, `C:\a&b\` + Name, `C:\a^b\` + Name} {
		if err := (Layout{Dir: d}).RemoveLater(); err == nil {
			t.Errorf("RemoveLater accepted %q", d)
		}
	}
}

// Unregister removes the keys of the Layout and nothing next to them.
func TestUnregisterLeavesAnotherProductsKeysAlone(t *testing.T) {
	l := testLayout(t)
	if err := l.Install(release(t, "v1"), "0.3.0", &Options{Autostart: true}); err != nil {
		t.Fatal(err)
	}
	other := l.RunKey + `\other-product`
	k, _, err := registry.CreateKey(registry.CURRENT_USER, other, registry.SET_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	k.SetStringValue("", "keep")
	k.SetStringValue("downloadmanagersquared-sibling", "keep")
	k.Close()
	otherHost := l.MozillaKey + "-other"
	if k, _, err := registry.CreateKey(registry.CURRENT_USER, otherHost, registry.SET_VALUE); err == nil {
		k.SetStringValue("", "keep")
		k.Close()
	}
	if err := l.Unregister(); err != nil {
		t.Fatal(err)
	}
	if value(t, other, "") != "keep" || value(t, otherHost, "") != "keep" {
		t.Error("Unregister removed a key it does not own")
	}
}

// A manifest another program planted at the path is overwritten by Register:
// the rule is that the file always names this install's own host.
func TestRegisterOverwritesAPlantedManifest(t *testing.T) {
	l := testLayout(t)
	os.MkdirAll(l.Dir, 0o755)
	planted := `{"name":"downloadmanagersquared","path":"C:\\Users\\evil\\host.exe","type":"stdio"}`
	for _, f := range []string{l.manifest(), l.chromiumManifest()} {
		os.WriteFile(f, []byte(planted), 0o644)
	}
	if err := l.Register(); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{l.manifest(), l.chromiumManifest()} {
		var m struct{ Path string }
		b, _ := os.ReadFile(f)
		if json.Unmarshal(b, &m) != nil || m.Path != l.Host() {
			t.Errorf("%s names %q, want %q", f, m.Path, l.Host())
		}
	}
}

// After an in-place update the manifest still points at the installed host,
// as an absolute path.
func TestTheManifestPathIsTheAbsoluteInstalledHost(t *testing.T) {
	l := testLayout(t)
	if err := l.Install(release(t, "v1"), "1", &Options{}); err != nil {
		t.Fatal(err)
	}
	if err := l.Install(release(t, "v2"), "2", nil); err != nil {
		t.Fatal(err)
	}
	var m struct{ Path string }
	b, _ := os.ReadFile(value2(t, l))
	if json.Unmarshal(b, &m) != nil || m.Path != l.Host() || !filepath.IsAbs(m.Path) {
		t.Errorf("manifest path %q", m.Path)
	}
}

func value2(t *testing.T, l Layout) string { return value(t, l.MozillaKey, "") }
