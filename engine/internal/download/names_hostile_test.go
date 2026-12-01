package download

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// plainName is a name Windows keeps as written: no stream mark, no trailing dot or
// space, no direction character, no control character, not a device name.
func plainName(n string) bool {
	if n == "" || n == "." || n == ".." || strings.ContainsAny(n, "<>:\"|?*/\\") || strings.HasSuffix(n, ".") || strings.HasSuffix(n, " ") || !utf8.ValidString(n) {
		return false
	}
	for _, r := range n {
		if r < 32 || isBidiRune(r) {
			return false
		}
	}
	base, _, _ := strings.Cut(n, ".")
	switch strings.ToUpper(strings.TrimRight(base, " ")) {
	case "CON", "PRN", "AUX", "NUL", "COM1", "COM2", "COM9", "LPT1", "LPT9":
		return false
	}
	return len(n) <= 255
}

func isBidiRune(r rune) bool {
	return r == 0x061C || r == 0x200E || r == 0x200F || 0x202A <= r && r <= 0x202E || 0x2066 <= r && r <= 0x2069
}

// serveRaw answers every request with the given Content-Disposition values, as sent.
func serveRaw(t *testing.T, disp ...string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if disp != nil {
			w.Header()["Content-Disposition"] = disp
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		http.ServeContent(w, r, "", time.Time{}, strings.NewReader("hostile bytes"))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// addHostile runs a download of srv's file into save and returns its end status.
func addHostile(t *testing.T, srvURL, save string) *Download {
	t.Helper()
	env := &testEnv{ifaces: []Iface{iface("eth", 1, 0)}, main: "eth", finished: make(chan struct{})}
	d := New(env, State{ID: "h", URL: srvURL, Dir: save, Size: -1, Status: StatusQueued})
	t.Cleanup(d.dropParked)
	d.Start()
	deadline := time.Now().Add(20 * time.Second)
	for s := d.Summary().Status; s != StatusCompleted && s != StatusFailed; s = d.Summary().Status {
		if time.Now().After(deadline) {
			t.Fatalf("no end: %+v", d.Summary())
		}
		time.Sleep(10 * time.Millisecond)
	}
	return d
}

// Whatever name a server picks (a Content-Disposition, or the URL's path), a
// download is refused or saved under a plain name directly in its folder: nothing is
// written anywhere else, no stream is made, and no file that was there is touched.
func TestHostileFileNamesNeverLeaveTheFolderOrDisguiseTheFile(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("a", 199)
	for name, disp := range map[string][]string{
		"star with ..%2f":        {`attachment; filename*=UTF-8''..%2e%2e%2f`},
		"star with ../x":         {`attachment; filename*=UTF-8''..%2f..%2fevil.exe`},
		"NUL byte encoded":       {`attachment; filename*=UTF-8''a%00b.exe`},
		"dotdot":                 {`attachment; filename=".."`},
		"dot":                    {`attachment; filename="."`},
		"trailing space":         {`attachment; filename="x.exe "`},
		"trailing dot":           {`attachment; filename="x.exe."`},
		"device AUX.":            {`attachment; filename="AUX."`},
		"device COM1 .txt":       {`attachment; filename="COM1 .txt"`},
		"NUL stream":             {`attachment; filename="NUL:stream"`},
		"stream on a name":       {`attachment; filename="host.txt:evil.exe"`},
		"8.3 name":               {`attachment; filename="PROGRA~1"`},
		"long name long ext":     {`attachment; filename="` + strings.Repeat("é", 95) + "." + strings.Repeat("ù", 10) + `"`},
		"cut leaves a dot":       {`attachment; filename="` + long + "." + strings.Repeat("b", 30) + `"`},
		"cut leaves a space":     {`attachment; filename="` + long + " " + strings.Repeat("b", 30) + `"`},
		"the part suffix":        {`attachment; filename="a.exe.dms.part"`},
		"the write test name":    {`attachment; filename=".dms-write-test-1234"`},
		"two filename params":    {`attachment; filename="a.txt"; filename="b.exe"`},
		"two headers":            {`attachment; filename="a.txt"`, `attachment; filename="..\\b.exe"`},
		"backslashes":            {`attachment; filename="..\\..\\Windows\\x.dll"`},
		"absolute":               {`attachment; filename="C:\\Windows\\x.dll"`},
		"UNC":                    {`attachment; filename="\\\\server\\share\\x"`},
		"RLO":                    {"attachment; filename*=UTF-8''evil%E2%80%AEfdp.exe"},
		"isolate":                {"attachment; filename*=UTF-8''a%E2%81%A6b.exe"},
		"empty":                  {`attachment; filename=""`},
		"bad charset":            {`attachment; filename*=UTF-9''x`},
		"invalid percent":        {`attachment; filename*=UTF-8''%zz%`},
		"case of the .part file": {`attachment; filename="HOSTILE.EXE.DMS.PART"`},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			save := filepath.Join(root, "save")
			os.Mkdir(save, 0o755)
			keep := filepath.Join(save, "a.txt")
			os.WriteFile(keep, []byte("mine"), 0o644)
			srv := serveRaw(t, disp...)
			d := addHostile(t, srv.URL+"/file", save)
			if got, _ := os.ReadFile(keep); string(got) != "mine" {
				t.Fatalf("a file that was there is now %q", got)
			}
			if es, _ := os.ReadDir(root); len(es) != 1 {
				t.Fatalf("something was written beside the folder: %v", es)
			}
			if d.Summary().Status == StatusCompleted {
				if f := d.Summary().Filename; !plainName(f) || filepath.Base(f) != f {
					t.Fatalf("saved as %q", f)
				}
			}
			filepath.WalkDir(save, func(p string, e os.DirEntry, err error) error {
				if err == nil && p != save && filepath.Dir(p) != save {
					t.Errorf("%s is below the folder: a name made a directory", p)
				}
				if err == nil && e.Type().IsRegular() && p != keep && d.Summary().Status == StatusCompleted && !plainName(e.Name()) && !strings.HasSuffix(e.Name(), partSuffix) {
					t.Errorf("file %q is not a plain name", e.Name())
				}
				return nil
			})
		})
	}
}

// The URL's own path names the file when the server gives none: %5c..%5c and %00 stay in the folder too.
func TestHostileURLPathsNameNothingOutsideTheFolder(t *testing.T) {
	t.Parallel()
	for _, p := range []string{"/%5c..%5c..%5cevil.exe", "/..%2f..%2fevil.exe", "/a%00b.exe", "/x.exe%20", "/%e2%80%aefdp.exe", "/CON", "/a:b.exe"} {
		t.Run(p, func(t *testing.T) {
			root := t.TempDir()
			save := filepath.Join(root, "save")
			os.Mkdir(save, 0o755)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "hostile bytes") }))
			defer srv.Close()
			d := addHostile(t, srv.URL+p, save)
			if es, _ := os.ReadDir(root); len(es) != 1 {
				t.Fatalf("something was written beside the folder: %v", es)
			}
			if d.Summary().Status == StatusCompleted && !plainName(d.Summary().Filename) {
				t.Fatalf("saved as %q", d.Summary().Filename)
			}
			es, _ := os.ReadDir(save)
			for _, e := range es {
				if e.IsDir() {
					t.Errorf("a directory %q was made", e.Name())
				}
			}
		})
	}
}

// A finished download never takes the name of a file already there, whatever the case.
func TestAFinishedDownloadNeverReplacesAFileWithTheSameNameInAnotherCase(t *testing.T) {
	t.Parallel()
	save := t.TempDir()
	os.WriteFile(filepath.Join(save, "Report.PDF"), []byte("mine"), 0o644)
	srv := serveRaw(t, `attachment; filename="report.pdf"`)
	d := addHostile(t, srv.URL+"/f", save)
	if d.Summary().Status != StatusCompleted {
		t.Fatalf("%+v", d.Summary())
	}
	if got, _ := os.ReadFile(filepath.Join(save, "Report.PDF")); string(got) != "mine" {
		t.Fatalf("the file there is now %q", got)
	}
	if f := d.Summary().Filename; strings.EqualFold(f, "report.pdf") {
		t.Fatalf("saved as %q, the name of the file there", f)
	}
}
