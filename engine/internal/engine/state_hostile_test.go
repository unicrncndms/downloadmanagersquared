package engine

import (
	"downloadmanagersquared/engine/internal/download"
	"downloadmanagersquared/engine/internal/resolver"
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func plantState(t *testing.T, dir, kind, name, js string) string {
	t.Helper()
	p := filepath.Join(dir, kind, name+".json")
	if err := os.WriteFile(p, []byte(js), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// A state file anyone with write access to the data folder could plant is refused on load, not
// repaired: set aside as .broken, not listed, not saved, and nothing written beside the data folder.
// Decision pinned here: refused (the user is told, as for an unreadable file), not sanitised.
func TestHostileStatesAreSetAsideOnLoad(t *testing.T) {
	t.Parallel()
	sys := `C:\\Windows\\System32`
	for name, js := range map[string]string{
		"id with a path":          `{"id":"..\\..\\evil","url":"https://example.com/a","dir":"C:\\Users","status":"queued"}`,
		"id of 4 KB":              `{"id":"` + strings.Repeat("a", 4096) + `","url":"https://example.com/a","dir":"C:\\Users","status":"queued"}`,
		"filename with a path":    `{"id":"h1","url":"https://example.com/a","dir":"C:\\Users","filename":"..\\x.exe","status":"queued"}`,
		"filename with a stream":  `{"id":"h1","url":"https://example.com/a","dir":"C:\\Users","filename":"a.txt:evil.exe","status":"queued"}`,
		"dir is a system folder":  `{"id":"h1","url":"https://example.com/a","dir":"` + sys + `","status":"queued"}`,
		"folder into is system":   `{"id":"h1","url":"https://example.com/a","dir":"C:\\Users","folder":{"on":true,"into":"` + sys + `"},"status":"queued"}`,
		"folder out is system":    `{"id":"h1","url":"https://example.com/a","dir":"C:\\Users","folder":{"on":true,"out":"` + sys + `\\drivers"},"status":"queued"}`,
		"dir is a device path":    `{"id":"h1","url":"https://example.com/a","dir":"\\\\.\\pipe\\x","status":"queued"}`,
		"torrent id with a path":  `{"id":"..\\evil","magnet":"magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567","dir":"C:\\Users"}`,
		"torrent dir is a system": `{"id":"t9","magnet":"magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567","dir":"` + sys + `"}`,
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, "data")
			e, err := open(dir, nil)
			if err != nil {
				t.Fatal(err)
			}
			e.Shutdown()
			kind := "downloads"
			if strings.Contains(name, "torrent") {
				kind = "torrents"
			}
			p := plantState(t, dir, kind, "planted", js)
			e, err = open(dir, nil)
			if err != nil {
				t.Fatal(err)
			}
			e.updateSnapshot(0)
			if n := len(e.Snapshot().Downloads); n != 0 {
				t.Fatalf("%d downloads were taken from a hostile state", n)
			}
			e.Shutdown() // saves what is listed
			if _, err := os.Stat(p + ".broken"); err != nil {
				t.Errorf("not set aside: %v", err)
			}
			if es, _ := os.ReadDir(root); len(es) != 1 {
				t.Errorf("something was written beside the data folder: %v", es)
			}
		})
	}
}

// A saved state that is plain is taken: the refusal is only for ids and names that are paths and for
// folders that are not allowed, so a user's own folder and a link on this machine load as ever.
// Pinned: a link to 127.0.0.1 loads (links the user adds may point there); a file: link loads and fails when started, reading nothing.
func TestPlainStatesStillLoad(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	save := t.TempDir()
	js := func(id, url string) string {
		return `{"id":"` + id + `","url":"` + url + `","dir":"` + strings.ReplaceAll(save, `\`, `\\`) + `","filename":"a b (1).iso","status":"paused"}`
	}
	e, err := open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	e.Shutdown()
	plantState(t, dir, "downloads", "a", js("0123456789abcdef", "https://example.com/a"))
	plantState(t, dir, "downloads", "b", js("b2", "http://127.0.0.1/a"))
	plantState(t, dir, "downloads", "c", js("c3", "file:///C:/Windows/win.ini"))
	e, err = open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	e.updateSnapshot(0)
	if n := len(e.Snapshot().Downloads); n != 3 {
		t.Fatalf("%d of 3 plain states loaded", n)
	}
}

// settings.json naming a device or a place downloads must not go: the default download folder is used.
// A network share is still allowed (decided with the device-path refusal): pinned.
func TestSettingsSaveDirIsCheckedOnLoad(t *testing.T) {
	t.Parallel()
	for dir, kept := range map[string]bool{
		`\\\\.\\pipe\\x`:               false,
		`\\\\?\\GLOBALROOT\\Device\\x`: false,
		`C:\\Windows\\System32`:        false,
		`\\\\server\\share\\dl`:        true,
	} {
		p := filepath.Join(t.TempDir(), "settings.json")
		os.WriteFile(p, []byte(`{"saveDir":"`+dir+`"}`), 0o600)
		s, _ := loadSettings(p)
		got := strings.EqualFold(s.SaveDir, strings.ReplaceAll(dir, `\\`, `\`))
		if got != kept {
			t.Errorf("saveDir %s: kept %v (is %q), want %v", dir, got, s.SaveDir, kept)
		}
	}
}

// A settings file or a saved state far bigger than the engine ever writes is refused before it is read into memory.
func TestAnOversizedFileIsRefusedBeforeItIsRead(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	e, err := open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	e.Shutdown()
	big := func(p string) {
		f, err := os.Create(p)
		if err != nil {
			t.Fatal(err)
		}
		f.Truncate(maxStateFile + 1)
		f.Close()
	}
	sp := filepath.Join(dir, "settings.json")
	big(sp)
	s, broken := loadSettings(sp)
	if !broken || s.MaxParallel == 0 {
		t.Fatalf("settings: broken %v, %+v", broken, s.MaxParallel)
	}
	if _, err := os.Stat(sp + ".broken"); err != nil {
		t.Errorf("settings not set aside: %v", err)
	}
	st := filepath.Join(dir, "downloads", "big.json")
	big(st)
	states, n := readStates[download.State](filepath.Join(dir, "downloads"))
	if len(states) != 0 || n != 1 {
		t.Fatalf("states %d, broken %d", len(states), n)
	}
}

// A recipes.json over 4 MiB is set aside unread, and the engine starts without recipes.
func TestHugeRecipesFileIsSetAside(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "recipes.json")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	f.Truncate(4<<20 + 1)
	f.Close()
	r := openRecipes(dir)
	if r == nil {
		t.Fatal("no recipe store")
	}
	if _, err := os.Stat(path + ".broken"); err != nil {
		t.Fatalf("not set aside: %v", err)
	}
}

// A stepbacks.json over 4 MiB is not read: the engine starts without step-backs.
func TestHugeStepBacksFileIsNotRead(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	f, err := os.Create(filepath.Join(dir, "stepbacks.json"))
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString(`{"a.example":1}`)
	f.Truncate(4<<20 + 1)
	f.Close()
	if s := openStepBacks(dir); len(s.m) != 0 {
		t.Fatalf("read %d step-backs", len(s.m))
	}
}

// A junction at downloads\ is moved aside, so the target's files are never touched as state.
func TestJunctionAtDownloadsIsMovedAside(t *testing.T) {
	t.Parallel()
	dir, target := t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(target, "x.json"), []byte("{}"), 0o644)
	link := filepath.Join(dir, "downloads")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Skipf("mklink: %v %s", err, out)
	}
	realSubdir(link)
	if fi, err := os.Lstat(link); err != nil || !fi.IsDir() || fi.Mode()&fs.ModeIrregular != 0 {
		t.Fatalf("downloads is not a plain folder: %v", err)
	}
	if _, err := os.Stat(filepath.Join(target, "x.json")); err != nil {
		t.Fatalf("target's file gone: %v", err)
	}
	if _, err := os.Lstat(link + ".link"); err != nil {
		t.Fatalf("not set aside: %v", err)
	}
	// Planted again while <name>.link is taken: still moved aside, nothing written through it.
	os.Remove(link)
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v %s", err, out)
	}
	if err := realSubdir(link); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(link, "y.json"), []byte("{}"), 0o644)
	if _, err := os.Stat(filepath.Join(target, "y.json")); err == nil {
		t.Fatal("a write went through the second junction")
	}
	if _, err := os.Lstat(link + ".link-2"); err != nil {
		t.Fatalf("the second link not set aside: %v", err)
	}
}

// The data folder gets a protected DACL for the user and SYSTEM only, set once.
func TestDataFolderIsOwnerOnly(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	ownerOnly(dir)
	sd, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	if ctl, _, _ := sd.Control(); ctl&windows.SE_DACL_PROTECTED == 0 {
		t.Fatal("DACL not protected")
	}
	if s := sd.String(); strings.Contains(s, ";;;BU)") || strings.Contains(s, ";;;WD)") || strings.Contains(s, ";;;AU)") {
		t.Fatalf("others still have access: %s", s)
	}
	f := filepath.Join(dir, "x.json")
	if err := os.WriteFile(f, []byte("{}"), 0o600); err != nil {
		t.Fatalf("the user can't write in it: %v", err)
	}
}

// When the unreadable recipes.json can't be set aside either, the engine still
// gets a store (in memory): a nil one would panic every recipes call.
func TestRecipesThatCannotBeSetAsideStillGiveAStore(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "recipes.json"), 0o700)                // read fails: not a file
	os.MkdirAll(filepath.Join(dir, "recipes.json.broken", "keep"), 0o700) // rename onto it fails
	r := openRecipes(dir)
	if r == nil {
		t.Fatal("no recipe store")
	}
	if err := r.Set("a.test", &resolver.Recipe{}); err != nil {
		t.Fatal(err)
	}
	if len(r.All()) != 1 {
		t.Fatal("the store does not keep a recipe")
	}
}

func TestAStateThatPointsDeletionAtItsOwnFolderIsNotTaken(t *testing.T) {
	for name, state := range map[string]string{
		"dot as file name":       `{"id":"a1","filename":"."}`,
		"move folder over dir":   `{"id":"a1","dir":"C:\\Users\\u\\Documents\\dl","folder":{"moveOut":"C:\\Users\\u\\Documents"}}`,
		"move folder is the out": `{"id":"a1","folder":{"out":"D:\\x\\y","moveOut":"D:\\X\\Y"}}`,
	} {
		if unsafeState([]byte(state)) == "" {
			t.Errorf("%s: taken", name)
		}
	}
	if why := unsafeState([]byte(`{"id":"a1","dir":"D:\\dl","folder":{"out":"D:\\dl\\x","moveOut":"E:\\dl\\x"}}`)); why != "" {
		t.Errorf("a move to another drive refused: %s", why)
	}
}

// A junction made since a move was cut short can make its two folders one.
func TestAMoveFolderThatNowLeadsToTheSourceIsNotTaken(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "src")
	link := filepath.Join(root, "link")
	if err := os.Mkdir(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, src).CombinedOutput(); err != nil {
		t.Skipf("no junction: %v %s", err, out)
	}
	state, _ := json.Marshal(map[string]any{"id": "a1", "folder": map[string]string{"out": src, "moveOut": link}})
	if unsafeState(state) == "" {
		t.Fatal("a move folder that is the source by a junction was taken")
	}
}
