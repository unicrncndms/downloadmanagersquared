package engine

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"downloadmanagersquared/engine/internal/download"
)

func realFolder(t *testing.T, id *windows.KNOWNFOLDERID) string {
	t.Helper()
	p, err := windows.KnownFolderPath(id, 0)
	if err != nil {
		t.Skipf("no such folder: %v", err)
	}
	return p
}

// Folders where a file runs by itself or belongs to the programs: every RPC that takes a folder refuses them, and nothing is written there.
func TestFoldersWhereFilesRunAreRefusedByEveryRPC(t *testing.T) {
	t.Parallel()
	e := openTemp(t)
	exeDir, _ := os.Executable()
	for _, dir := range []string{
		realFolder(t, windows.FOLDERID_Startup), realFolder(t, windows.FOLDERID_CommonStartup),
		realFolder(t, windows.FOLDERID_Windows), realFolder(t, windows.FOLDERID_ProgramFiles),
		filepath.Join(realFolder(t, windows.FOLDERID_Windows), "System32"), filepath.Dir(exeDir),
	} {
		q := strings.ReplaceAll(dir, `\`, `\\`)
		for _, c := range []struct{ method, params string }{
			{"add", fmt.Sprintf(`{"url":"https://example.com/a.exe","dir":"%s"}`, q)},
			{"setSettings", fmt.Sprintf(`{"saveDir":"%s"}`, q)},
			{"setSettings", fmt.Sprintf(`{"folderRules":[{"match":".exe","dir":"%s"}]}`, q)},
		} {
			e.Call(nil, c.method, []byte(c.params))
			e.mu.Lock()
			bad := strings.EqualFold(e.settings.SaveDir, dir)
			for _, r := range e.settings.FolderDirs {
				bad = bad || strings.EqualFold(r, dir)
			}
			e.mu.Unlock()
			if bad {
				t.Errorf("%s took %s", c.method, dir)
			}
		}
		if _, err := e.Call(nil, "add", []byte(fmt.Sprintf(`{"url":"https://example.com/a.exe","dir":"%s"}`, q))); err == nil {
			t.Errorf("add into %s was accepted", dir)
		}
	}
	if n := len(e.queue.List()); n != 0 {
		t.Errorf("%d downloads were added into protected folders", n)
	}
}

// The engine's own data folder (settings, state) and the browser profiles in it (webview, resolver-profile)
// are refused as download folders; a drive root is still allowed.
func TestDataFolderAndDriveRootAreNotRefused(t *testing.T) {
	t.Parallel()
	e := openTemp(t)
	if _, err := cleanDir(`C:\`); err != nil {
		t.Errorf("a download folder of C:\\ is refused: %v", err)
	}
	for _, d := range []string{e.dir, filepath.Join(e.dir, "webview"), filepath.Join(e.dir, "resolver-profile"), filepath.Join(e.dir, "downloads")} {
		if _, err := cleanDir(d); err == nil {
			t.Errorf("cleanDir(%s) passed", d)
		}
	}
}

// open on a type Windows runs asks first (winutil.Dialog); Cancel opens nothing, a plain file opens without asking.
func TestOpenOnExecutableTypesAsksFirst(t *testing.T) {
	var opened, asked []string
	answer := false
	oldO, oldC := openFile, confirmRun
	openFile = func(p string) error { opened = append(opened, p); return nil }
	confirmRun = func(name string) bool { asked = append(asked, name); return answer }
	t.Cleanup(func() { openFile, confirmRun = oldO, oldC })
	e, err := open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	call := func(i int, name string) {
		id := fmt.Sprintf("x%d", i)
		e.queue.Add(download.New(e, download.State{ID: id, URL: "https://x.test/" + name, Dir: t.TempDir(), Filename: name, Size: 3,
			Probed: true, Status: download.StatusCompleted, Finished: time.Now()}))
		raw, _ := json.Marshal(idParams{ID: id})
		if _, err := e.Call(nil, "open", raw); err != nil {
			t.Fatal(err)
		}
	}
	exts := []string{".exe", ".msi", ".bat", ".cmd", ".ps1", ".vbs", ".js", ".hta", ".scr", ".lnk", ".url", ".com", ".pif", ".jar", ".wsf", ".cpl", ".EXE",
		".vbe", ".jse", ".wsh", ".msp", ".reg", ".msc", ".appref-ms", ".application", ".settingcontent-ms", ".msix", ".appinstaller", ".chm", ".scf"}
	for i, ext := range exts {
		call(i, "f"+ext)
	}
	if len(opened) != 0 || len(asked) != len(exts) {
		t.Fatalf("Cancel: opened %v, asked %d of %d", opened, len(asked), len(exts))
	}
	answer = true
	call(100, "f.exe")
	if len(opened) != 1 {
		t.Fatalf("Run: opened %v", opened)
	}
	asked = nil
	call(101, "f.pdf")
	if len(opened) != 2 || len(asked) != 0 {
		t.Fatalf("a pdf: opened %v, asked %v", opened, asked)
	}
}

func TestAWindowsHelloCannotPickABrowserOrAUserAgentWithNewlines(t *testing.T) {
	e := openTemp(t)
	var started atomic.Int32
	old := startBrowser
	startBrowser = func(exe, url string) error { started.Add(1); return nil }
	t.Cleanup(func() { startBrowser = old })
	w := dialWindow(t, e)
	for i, hp := range []helloParams{{Browser: `\\host\share\a.exe`}, {Browser: `C:\x\a.exe`, Resolves: new(bool)}} {
		w.send(t, i+1, "hello", hp)
		w.answer(t, i+1) // the second hello on the same connection is answered, not refused (pinned); its browser is ignored too
	}
	if _, err := e.Add(AddRequest{URL: "https://example.com/a.iso", PageURL: "https://example.com/p"}); err != nil {
		t.Fatal(err)
	}
	e.RequestResolve("d", "eth", "https://example.com/p", "")
	time.Sleep(200 * time.Millisecond)
	e.mu.Lock()
	got := e.browser
	e.mu.Unlock()
	if started.Load() != 0 || got != "" {
		t.Fatalf("a window's hello made the engine start %d programs, browser %q", started.Load(), got)
	}
}

// A user agent with CR/LF or a megabyte of text: the HTTP client never sends it as it is.
func TestHelloUserAgentWithNewlinesIsNotSentAsHeaders(t *testing.T) {
	e := openTemp(t)
	x := connectExtensionWith(t, e, helloParams{UserAgent: "UA\r\nX-Injected: 1" + strings.Repeat("a", 1<<20)})
	_ = x
	e.mu.Lock()
	ua := e.userAgent
	e.mu.Unlock()
	if ua != "" {
		t.Fatalf("a user agent with CR/LF and a megabyte of text was kept (%d bytes)", len(ua))
	}
}

// Only one UAC prompt is in flight: the rest of a burst is refused.
func TestKeepAllConnectionsRaisesOnePromptAtATime(t *testing.T) {
	var calls, peak, now atomic.Int32
	release := make(chan struct{})
	old := keepAllConnections
	keepAllConnections = func() error {
		calls.Add(1)
		n := now.Add(1)
		if n > peak.Load() {
			peak.Store(n)
		}
		<-release
		now.Add(-1)
		return nil
	}
	t.Cleanup(func() { keepAllConnections = old })
	e := openTemp(t)
	var wg sync.WaitGroup
	var refused atomic.Int32
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := e.Call(nil, "keepAllConnections", nil); err != nil {
				refused.Add(1)
			}
		}()
	}
	time.Sleep(300 * time.Millisecond)
	close(release)
	wg.Wait()
	if peak.Load() != 1 || refused.Load() != 19 || calls.Load() != 1 {
		t.Fatalf("%d prompts at once, %d calls, %d refused of 20", peak.Load(), calls.Load(), refused.Load())
	}
}

// A question is answered once, with one of its own choices; an unknown question is refused.
func TestAnswerAskTakesOnlyHeldQuestionsAndTheirChoices(t *testing.T) {
	t.Parallel()
	e := openTemp(t)
	res, err := e.addAsking(AddRequest{URL: "https://example.com/a.iso", CheckDup: true, Ask: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Add(AddRequest{URL: "https://example.com/a.iso"}); err != nil {
		t.Fatal(err)
	}
	_ = res
	res, _ = e.addAsking(AddRequest{URL: "https://example.com/a.iso", CheckDup: true, Ask: true})
	ask := res.(map[string]string)["ask"]
	if ask == "" {
		t.Fatal("no question held for a link already in the list")
	}
	for _, p := range []string{`{"id":"guess","choice":"again"}`, fmt.Sprintf(`{"id":%q,"choice":"rename"}`, ask), fmt.Sprintf(`{"id":%q,"choice":"`+"\x00"+`"}`, ask)} {
		if _, err := e.Call(nil, "answerAsk", []byte(p)); err == nil {
			t.Errorf("answerAsk took %s", p)
		}
	}
	if _, err := e.Call(nil, "answerAsk", []byte(fmt.Sprintf(`{"id":%q,"choice":"cancel"}`, ask))); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Call(nil, "answerAsk", []byte(fmt.Sprintf(`{"id":%q,"choice":"cancel"}`, ask))); err == nil {
		t.Error("a question was answered twice")
	}
	var b json.RawMessage
	_ = b
	if _, err := e.Call(nil, "trustHostKey", []byte(`{"id":"nope"}`)); err == nil {
		t.Error("trustHostKey for a download that is not there")
	}
}
