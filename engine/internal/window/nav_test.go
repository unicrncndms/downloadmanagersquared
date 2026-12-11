package window

import (
	"bytes"
	"io/fs"
	"log"
	"os"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"
)

func TestOursIsOnlyTheWindowsOwnPagesAndItsMissingNote(t *testing.T) {
	t.Parallel()
	for uri, want := range map[string]bool{
		origin + "ui/popup.html?window":     true,
		origin + "ui/settings.html#pia":     true,
		"about:blank":                       true,
		"data:text/html,<b>pages missing":   true, // pins the missing-pages note (NavigateToString): a page cannot navigate its top frame to data: (Chromium blocks it)
		"https://dms.invalid.evil.example/": false,
		"https://dms.invalid@evil/":         false,
		"https://dms.invalid:443@evil/":     false,
		"https://evil/https://dms.invalid/": false,
		"HTTPS://DMS.INVALID/":              false, // WebView2 hands over the address lower-cased
		"http://dms.invalid/":               false,
		"javascript:alert(1)":               false,
		"file:///C:/Windows/win.ini":        false,
		"blob:https://dms.invalid/x":        false,
		"ms-msdt:/id PCWDiagnostic":         false,
		"about:blank#x":                     false,
		"about:srcdoc":                      false,
		"":                                  false,
	} {
		if got := ours(uri); got != want {
			t.Errorf("ours(%q) = %v, want %v", uri, got, want)
		}
	}
}

func TestOpenOutsideOpensOnlyWebLinksNotOurOwn(t *testing.T) {
	opened := make(chan string, 8)
	was := shellOpen
	shellOpen = func(u string) error { opened <- u; return nil }
	t.Cleanup(func() { shellOpen = was })
	for _, uri := range []string{
		"javascript:alert(1)", "file:///C:/Windows/win.ini", "data:text/html,x", "blob:https://evil/x", "ms-msdt:/id x",
		"mailto:a@b.example", "chrome://settings", "about:blank", "C:\\Windows\\System32\\calc.exe", "",
		origin + "ui/popup.html", "https://dms.invalid/", "\x00https://evil.example/", "https://evil.example/\r\nx",
	} {
		openOutside(uri)
	}
	openOutside("https://example.org/a?b=1")
	select {
	case u := <-opened:
		if u != "https://example.org/a?b=1" {
			t.Fatalf("opened %q first", u)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a web link was not opened")
	}
	select {
	case u := <-opened:
		t.Fatalf("opened %q", u)
	case <-time.After(200 * time.Millisecond):
	}
}

func TestAFailedOpenLogsTheHostOnlyNeverTheCredentials(t *testing.T) {
	var buf lockedBuffer // the log is written from openOutside's goroutine
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	done := make(chan struct{})
	was := shellOpen
	shellOpen = func(string) error { defer close(done); return fs.ErrInvalid }
	t.Cleanup(func() { shellOpen = was })
	openOutside("https://user:s3cret@host.example/" + strings.Repeat("a", 2000) + "?token=abc123")
	<-done
	for i := 0; i < 100 && buf.Len() == 0; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	out := buf.String()
	if !strings.Contains(out, "host.example") || strings.Contains(out, "s3cret") || strings.Contains(out, "user") || strings.Contains(out, "abc123") || len(out) > 300 {
		t.Errorf("log: %.200s", out)
	}
}

func TestPageURLStaysOnTheWindowsOrigin(t *testing.T) {
	t.Parallel()
	for view, want := range map[string]string{
		"":                      origin + "ui/popup.html?window",
		Settings:                origin + "ui/settings.html#settings",
		"#pia":                  origin + "ui/settings.html#pia",
		"//evil.example/":       origin + "ui/settings.html",
		"?x":                    origin + "ui/settings.html",
		"@evil.example/":        origin + "ui/settings.html",
		"/../../x":              origin + "ui/settings.html",
		"https://evil.example/": origin + "ui/settings.html",
		"#//evil.example/":      origin + "ui/settings.html#//evil.example/", // still after the page's own hash
	} {
		if got := pageURL(view); got != want {
			t.Errorf("pageURL(%q) = %q, want %q", view, got, want)
		}
		if !ours(pageURL(view)) {
			t.Errorf("pageURL(%q) is not ours", view)
		}
	}
}

func TestReadPageServesOnlyTheCarriedPages(t *testing.T) {
	t.Parallel()
	pages := fstest.MapFS{"ui/popup.html": {Data: []byte("popup")}, "secret.txt": {Data: []byte("no")}}
	for uri, want := range map[string]string{
		origin + "ui/popup.html":       "popup",
		origin + "ui/popup.html?x=1#y": "popup",
		origin + "ui/popup.html#/../x": "popup",
		origin + "ui/missing.html":     "",
		origin + "/../../x":            "",
		origin + "ui/../secret.txt":    "", // not a valid path: no walking out of a folder
		origin + "../secret.txt":       "",
		origin + "ui//popup.html":      "",
		origin + `ui\popup.html`:       "",
		origin + "":                    "",
		origin + "ui/popup.html%00.js": "",
		origin + "ui/popup.html/":      "",
		origin + "?ui/popup.html":      "",
	} {
		_, body, _ := readPage(pages, uri)
		if string(body) != want {
			t.Errorf("readPage(%q) = %q, want %q", uri, body, want)
		}
	}
	if _, body, _ := readPage(nil, origin+"ui/popup.html"); body != nil {
		t.Error("pages missing, yet a body")
	}
}

func TestAPageLogLineWithLineBreaksIsOneLogLine(t *testing.T) {
	var buf lockedBuffer // the log is written from openOutside's goroutine
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	v := &view{}
	v.fromPage(`{"log":"first\r\n2026/01/01 00:00:00 engine: forged line\nthird\u2028x"}`)
	if n := strings.Count(buf.String(), "\n"); n != 1 {
		t.Fatalf("%d lines logged: %q", n, buf.String())
	}
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) Len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Len()
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}
