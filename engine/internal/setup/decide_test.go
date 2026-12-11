package setup

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"downloadmanagersquared/engine/internal/winutil"
)

func TestTheDefaultButtonDoesWhatTheWindowShows(t *testing.T) {
	for _, c := range []struct {
		removal, done, installing bool
		browsers                  int
		want                      okStep
	}{
		{false, false, false, 0, okCheckDir},
		{false, false, true, 0, okNothing},
		{false, true, false, 2, okAddFirst},
		{false, true, false, 0, okGetFirefox},
		{true, false, false, 0, okRemove},
		{true, false, true, 0, okNothing},
		{true, true, false, 3, okClose},
	} {
		if got := okStepFor(c.removal, c.done, c.installing, c.browsers); got != c.want {
			t.Errorf("okStepFor(%+v) = %d, want %d", c, got, c.want)
		}
	}
}

func TestAPickedFolderGetsTheProgramsOwnFolder(t *testing.T) {
	for in, want := range map[string]string{
		`D:\Apps`:                        `D:\Apps\downloadmanagersquared`,
		`D:\Apps\downloadmanagersquared`: `D:\Apps\downloadmanagersquared`,
		`D:\Apps\DownloadManagerSquared`: `D:\Apps\DownloadManagerSquared`,
		`D:\`:                            `D:\downloadmanagersquared`,
	} {
		if got := underOwnFolder(in, "downloadmanagersquared"); got != want {
			t.Errorf("underOwnFolder(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestABrowserIsConnectedByItsOwnHello(t *testing.T) {
	ff, edge := `C:\Program Files\Mozilla Firefox\firefox.exe`, `C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`
	for _, c := range []struct {
		connected []string
		listed    int
		exe       string
		want      bool
	}{
		{nil, 1, ff, false},
		{[]string{`C:\Store\firefox.exe`}, 1, ff, true}, // one listed: any hello is its
		{[]string{`C:\Store\firefox.exe`}, 2, ff, false},
		{[]string{`c:\program files\mozilla firefox\FIREFOX.EXE`}, 2, ff, true},
		{[]string{ff}, 2, edge, false},
	} {
		if got := hello(c.connected, c.listed, c.exe); got != c.want {
			t.Errorf("hello(%q, %d, %q) = %t", c.connected, c.listed, c.exe, got)
		}
	}
}

func TestWhatTheInstallPagesSay(t *testing.T) {
	if installingNote(true) == installingNote(false) {
		t.Error("a folder that needs Windows' prompt reads the same as one that doesn't")
	}
	if got := installFailed(fmt.Errorf("copying: %w", winutil.ErrShown)); got != "Not installed." {
		t.Errorf("an error Install showed itself: %q", got)
	}
	if got := installFailed(errors.New("disk full")); got != "Could not install: disk full" {
		t.Errorf("got %q", got)
	}
	for _, c := range []struct {
		err  error
		head string
		kept bool
	}{
		{nil, "DMS² is uninstalled", false},
		{errors.New("a file was in use"), "DMS² is uninstalled", false},
		{fmt.Errorf("DMS² is running in another session: %w", ErrKept), "DMS² is not uninstalled", true},
	} {
		head, sub, kept := removedText(c.err)
		if head != c.head || kept != c.kept || sub == "" {
			t.Errorf("removedText(%v) = %q, %q, %t", c.err, head, sub, kept)
		}
	}
}

func TestExistingIsTheNearestFolderThatIs(t *testing.T) {
	dir := t.TempDir()
	if got := existing(filepath.Join(dir, "a", "b")); got != dir {
		t.Errorf("existing = %q, want %q", got, dir)
	}
	file := filepath.Join(dir, "f")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if got := existing(file); got != dir {
		t.Errorf("existing(a file) = %q, want its folder %q", got, dir)
	}
	if got := existing(""); got != "" {
		t.Errorf("existing(\"\") = %q", got)
	}
}
