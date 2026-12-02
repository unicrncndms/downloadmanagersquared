package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
)

func TestRPCNetworkDestinationNeedsPickerApproval(t *testing.T) {
	root := t.TempDir()
	e, err := open(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	share := `\\files.invalid\lab`
	dir := share + `\folder`
	picked := false
	e.pickFolder = func(_ uintptr, _, _ string) (string, bool) { return dir, picked }
	call := func(method string, args any) error {
		t.Helper()
		raw, err := json.Marshal(args)
		if err != nil {
			t.Fatal(err)
		}
		_, err = e.Call(nil, method, raw)
		return err
	}
	id, err := e.Add(AddRequest{URL: "https://example.test/fixture.zip", Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	for method, args := range map[string]any{
		"add":          map[string]string{"url": "https://example.test/fixture.zip", "dir": dir},
		"addFromFiles": map[string]string{"dir": dir},
		"browseFolder": map[string]string{"start": dir},
		"setDir":       map[string]string{"id": id, "dir": dir},
		"setFolder":    map[string]string{"id": id, "into": dir},
		"setSettings":  map[string]string{"saveDir": dir},
	} {
		if err := call(method, args); !errors.Is(err, errUnapprovedShare) {
			t.Errorf("%s accepted an unapproved network destination: %v", method, err)
		}
	}
	rules := map[string][]FolderRule{"folderRules": {{Match: ".zip", Dir: dir}}}
	if err := call("setSettings", rules); !errors.Is(err, errUnapprovedShare) {
		t.Fatalf("unapproved folder rule: %v", err)
	}
	if err := call("browseFolder", map[string]string{}); err != nil {
		t.Fatal(err)
	}
	if err := e.allowDestination(dir); !errors.Is(err, errUnapprovedShare) {
		t.Fatal("cancelling picker granted approval")
	}

	picked = true
	if err := call("browseFolder", map[string]string{}); err != nil {
		t.Fatal(err)
	}
	if err := call("setSettings", rules); err != nil {
		t.Fatal(err)
	}
	loaded, broken := loadSettings(filepath.Join(root, "settings.json"))
	if broken || loaded.allowDestination(`\\FILES.INVALID\LAB\other`) != nil {
		t.Fatal("approval did not persist for the share root")
	}
	if err := loaded.allowDestination(share + "-other"); !errors.Is(err, errUnapprovedShare) {
		t.Fatal("approval reached a different share")
	}
	if err := call("setSettings", map[string]string{"forgetNetworkShare": share}); err != nil {
		t.Fatal(err)
	}
	loaded, broken = loadSettings(filepath.Join(root, "settings.json"))
	if broken || !errors.Is(loaded.allowDestination(dir), errUnapprovedShare) || len(loaded.FolderRules) != 0 {
		t.Fatal("revocation did not persist or a stale rule still uses the share")
	}
}

func TestOldDestinationSettingsMigrateNetworkShares(t *testing.T) {
	oldRemote, oldMapped := isRemoteDrive, mappedShare
	isRemoteDrive = func(p string) bool { return filepath.VolumeName(p) == "Z:" }
	root := `\\files.invalid\mapped`
	mappedShare = func(volume string) string {
		if volume != "Z:" {
			panic(fmt.Sprintf("unexpected mapping for %s", volume))
		}
		return root
	}
	t.Cleanup(func() { isRemoteDrive, mappedShare = oldRemote, oldMapped })

	s := defaultSettings()
	s.SaveDir = `Z:\downloads`
	s.FolderRules = []FolderRule{{Match: ".zip", Dir: `\\files.invalid\archives\one`}}
	s.normalize()
	for _, dest := range []string{s.SaveDir, root, s.FolderRules[0].Dir} {
		if err := s.allowDestination(dest); err != nil {
			t.Errorf("legacy destination %s: %v", dest, err)
		}
	}
	root = `\\files.invalid\different`
	if err := s.allowDestination(`Z:\downloads`); !errors.Is(err, errUnapprovedShare) {
		t.Fatal("approval followed the drive letter to another share")
	}
}

func TestUnresolvedMappedDestinationsSurviveSettingsSave(t *testing.T) {
	oldRemote, oldMapped := isRemoteDrive, mappedShare
	isRemoteDrive = func(p string) bool { return filepath.VolumeName(p) == "Z:" }
	root := ""
	mappedShare = func(string) string { return root }
	t.Cleanup(func() { isRemoteDrive, mappedShare = oldRemote, oldMapped })

	e, err := open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	dir := `Z:\downloads`
	rule := FolderRule{Match: ".zip", Dir: `Z:\archives`}
	e.applySettings(func(s *Settings) {
		s.SaveDir, s.FolderRules, s.FolderDirs = dir, []FolderRule{rule}, []string{rule.Dir}
		s.NetworkShares = []string{`\\files.invalid\lab`}
	})
	s, broken := loadSettings(filepath.Join(e.dir, "settings.json"))
	if broken || s.SaveDir != dir || len(s.FolderRules) != 1 || s.FolderRules[0] != rule ||
		len(s.FolderDirs) != 1 || s.FolderDirs[0] != rule.Dir {
		t.Fatal("an unresolved mapping erased stored destinations")
	}
	for _, request := range []AddRequest{
		{URL: "https://example.test/a.bin"},
		{URL: "https://example.test/a.zip"},
		{URL: testMagnet, VPN: "off"},
	} {
		if _, err := e.Add(request); !errors.Is(err, errUnapprovedShare) {
			t.Errorf("add %q with unresolved mapping: %v", request.URL, err)
		}
	}
	if _, err := e.addAsking(AddRequest{URL: "https://example.test/a.zip"}); !errors.Is(err, errUnapprovedShare) {
		t.Errorf("add preflight with unresolved rule: %v", err)
	}
	root = `\\files.invalid\lab`
	if err := s.allowDestination(dir); err != nil {
		t.Fatalf("the approved mapping could not be reused after recovery: %v", err)
	}
}
