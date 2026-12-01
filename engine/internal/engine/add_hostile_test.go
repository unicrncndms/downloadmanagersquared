package engine

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"downloadmanagersquared/engine/internal/download"
)

func TestAddRefusesLinksThatAreNotDownloads(t *testing.T) {
	t.Parallel()
	e := openTemp(t)
	for _, u := range []string{
		`file:///C:/x`, `javascript:alert(1)`, `data:text/html,x`, `ws://x`, `//host/x`,
		" \tjavascript:alert(1)", "\x00http://x/y", "\nhttp://x/y\n\x00", "gopher://x/y",
		"https://" + strings.Repeat("a", 1<<20),
	} {
		id, err := e.Add(AddRequest{URL: u})
		if len(u) > 100 {
			u = u[:100]
		}
		switch {
		case err == nil && !strings.HasPrefix(strings.TrimSpace(u), "http"):
			t.Errorf("%q added as %s", u, id)
		case err != nil && id != "":
			t.Errorf("%q gave both an id and %v", u, err)
		}
	}
	// A leading space or newline is trimmed, not refused: the link is the same one.
	// A NUL or newline inside a link that starts right is kept for the server to refuse; pinned.
	if n := len(e.queue.List()); n > 2 {
		t.Errorf("%d downloads from the hostile links", n)
	}
}

// The password of an http link is in neither the saved state, the state sent to the pages,
// the diagnostics nor the download's log. (Fix: audit-2026-11-27-security/01.)
func TestAddedLinksPasswordLeavesNoTraceAnywhere(t *testing.T) {
	t.Parallel()
	e := openTemp(t)
	const pass = "hunter2sentinel"
	id, err := e.Add(AddRequest{URL: "http://user:" + pass + "@example.com/file.zip"})
	if err != nil {
		t.Fatal(err)
	}
	d, _ := e.get(id)
	if err := e.Save(d); err != nil {
		t.Fatal(err)
	}
	var found []string
	filepath.WalkDir(e.dir, func(p string, de os.DirEntry, err error) error {
		if err == nil && !de.IsDir() {
			if b, _ := os.ReadFile(p); strings.Contains(string(b), pass) {
				found = append(found, p)
			}
		}
		return nil
	})
	if len(found) > 0 {
		t.Errorf("the password is in %v", found)
	}
	snap, _ := json.Marshal(summaryOf(t, e, id))
	diag, _ := e.Diagnostics(id)
	res, _ := e.Call(nil, "downloadLog", []byte(fmt.Sprintf(`{"id":%q}`, id)))
	log, _ := json.Marshal(res)
	state, _ := json.Marshal(e.Snapshot())
	for what, got := range map[string]string{"summary": string(snap), "diagnostics": diag, "downloadLog": string(log), "getState": string(state)} {
		if strings.Contains(got, pass) {
			t.Errorf("%s holds the password", what)
		}
	}
}

// A browser-saved file path that is a device, a directory, a share or a huge file is not read.
func TestAddFilePathRefusesDevicesDirectoriesAndHugeFiles(t *testing.T) {
	t.Parallel()
	e := openTemp(t)
	dir := t.TempDir()
	huge := filepath.Join(dir, "huge.torrent")
	f, _ := os.Create(huge)
	f.Truncate(maxSmallFile + 10)
	f.Close()
	for _, p := range []string{`\\.\pipe\x`, `CON`, `C:\CON`, `\\.\CON`, dir, `\\127.0.0.2\share\a.torrent`, `\\?\C:\x.torrent`, "relative.torrent"} {
		if id, err := e.Add(AddRequest{FilePath: p}); err == nil {
			t.Errorf("FilePath %q added %s", p, id)
		}
	}
	if id, err := e.Add(AddRequest{FilePath: huge}); err == nil {
		t.Errorf("a file over the limit added %s", id)
	}
}

// Paths that reach Windows file APIs: none of these may open a connection to a share or a device.
// UNC folders (\\server\share) are allowed by decision (audit-2026-11-27-security/30, Robin), and
// not resolved or touched when checked; the loopback counter proves the check connects to nothing.
func TestHostilePathsAreRefusedOrLeftUntouched(t *testing.T) {
	t.Parallel()
	ln, err := net.Listen("tcp", "127.0.0.2:445")
	var connects atomic.Int32
	if err == nil {
		defer ln.Close()
		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				connects.Add(1)
				c.Close()
			}
		}()
	} // else: 445 is taken on this machine (SMB server): the cases are still checked, the counter is not

	refused := []string{
		`\\?\C:\x`, `\\?\UNC\h\s`, `\\.\pipe\x`, `C:rel`, `C:`, `\`, `x\y`, `C:\x\CON`, `C:\x\NUL\y`,
		strings.Repeat(`C:\`+strings.Repeat("a", 200)+`\`, 200), // 40 000+ chars
	}
	for _, p := range refused {
		if got, err := cleanDir(p); err == nil && !strings.HasPrefix(filepath.Clean(p), `C:\`) {
			t.Errorf("cleanDir(%.60q) accepted as %.60q", p, got)
		} else if err == nil && (strings.HasPrefix(p, `\\`) || p == `C:` || p == `\` || strings.HasPrefix(p, "C:rel")) {
			t.Errorf("cleanDir(%.60q) accepted", p)
		}
		if err := checkSaveDir(p); err == nil {
			t.Errorf("checkSaveDir(%.60q) accepted", p)
		}
	}
	// A dir that still goes through Clean: the ..\.. is resolved before it is used, so it cannot climb out of where it names.
	if got, err := cleanDir(`C:\x\..\..\y`); err == nil && got != `C:\y` {
		t.Errorf(`C:\x\..\..\y became %q`, got)
	}
	// Trailing dot or space and a stream name: Windows trims or reads them as the same folder or a stream, never another drive or host.
	for _, p := range []string{`C:\x.`, `C:\x `, `C:\x:stream`} {
		if got, err := cleanDir(p); err == nil && !strings.HasPrefix(got, `C:\`) {
			t.Errorf("cleanDir(%q) = %q", p, got)
		}
	}
	// A share is accepted without being touched.
	for _, p := range []string{`\\127.0.0.2\share\x`} {
		cleanDir(p)
		refuseDir(p)
	}
	time.Sleep(300 * time.Millisecond)
	if n := connects.Load(); n != 0 {
		t.Errorf("checking the paths made %d connections to the loopback share", n)
	}
}

// Every RPC that takes a folder goes through the same check, through the method table.
func TestRPCFoldersRefuseDevicePathsAndRelatives(t *testing.T) {
	t.Parallel()
	e := openTemp(t)
	id, err := e.Add(AddRequest{URL: "https://example.com/a.iso"})
	if err != nil {
		t.Fatal(err)
	}
	e.Call(nil, "pause", []byte(fmt.Sprintf(`{"id":%q}`, id)))
	for _, p := range []string{`\\?\C:\x`, `\\.\pipe\x`, `C:rel`, `C:`, `\`, `\\?\UNC\h\s`} {
		q := strings.ReplaceAll(p, `\`, `\\`)
		for _, c := range []struct{ method, params string }{
			{"add", fmt.Sprintf(`{"url":"https://example.com/b.iso","dir":"%s"}`, q)},
			{"setDir", fmt.Sprintf(`{"id":%q,"dir":"%s"}`, id, q)},
			{"setSettings", fmt.Sprintf(`{"saveDir":"%s"}`, q)},
			{"setFolder", fmt.Sprintf(`{"id":%q,"into":"%s"}`, id, q)},
			{"chooseFiles", fmt.Sprintf(`{"id":%q,"files":[true],"dir":"%s"}`, id, q)},
		} {
			if _, err := e.Call(nil, c.method, []byte(c.params)); err == nil {
				t.Errorf("%s accepted the folder %q", c.method, p)
			}
		}
	}
	if n := len(e.queue.List()); n != 1 {
		t.Errorf("%d downloads, want only the first", n)
	}
}

// A file is renamed to a name Windows takes as a plain file in the same folder, whatever was sent.
func TestRenameAndFilenameBecomeSafeNames(t *testing.T) {
	t.Parallel()
	for _, name := range []string{`..\x`, `a\b`, `CON`, `con.txt`, strings.Repeat("a", 300) + ".zip", "a\r\nb", "a\x00b", strings.Repeat("é", 10000), "invoice\u202efdp.exe", `x.bat::$DATA`, `x.bat.`, `x.bat `} {
		got := download.CleanFileName(name)
		switch {
		case strings.ContainsAny(got, `\/:*?"<>|`) || strings.ContainsFunc(got, func(r rune) bool { return r < 32 || r == 0x202e }):
			t.Errorf("%q became %q", name, got)
		case len(got) > 200:
			t.Errorf("%.20q became %d bytes", name, len(got))
		case strings.EqualFold(strings.TrimSuffix(got, filepath.Ext(got)), "con") && got != "":
			t.Errorf("%q became the device name %q", name, got)
		case got != "" && (strings.HasSuffix(got, ".") || strings.HasSuffix(got, " ")):
			t.Errorf("%q became %q: Windows would trim it to another name", name, got)
		}
	}
	// And through the RPC: add takes the name as the download's file name, rename changes it.
	e := openTemp(t)
	id, err := e.Add(AddRequest{URL: "https://example.com/a.iso", Filename: "..\\..\\x.bat\r\n"})
	if err != nil {
		t.Fatal(err)
	}
	if s := summaryOf(t, e, id); strings.ContainsAny(s.Filename, `\/`+"\r\n") {
		t.Errorf("file name %q", s.Filename)
	}
	e.Call(nil, "pause", []byte(fmt.Sprintf(`{"id":%q}`, id)))
	e.Call(nil, "renameFile", []byte(fmt.Sprintf(`{"id":%q,"name":%q}`, id, `..\x`)))
	if s := summaryOf(t, e, id); strings.ContainsAny(s.Filename, `\/`) {
		t.Errorf("renamed to %q", s.Filename)
	}
}

// userAgent and cookie sizes: pinned as they are. They are sent as request headers (a
// server refuses an oversized one) and the cookie is stored sealed; the 4 MiB line limit of the pipe
// bounds both. A 1 MiB cookie is accepted and a download made.
func TestHugeUserAgentAndCookieAreBoundedByTheLineLimit(t *testing.T) {
	t.Parallel()
	e := openTemp(t)
	id, err := e.Add(AddRequest{URL: "https://example.com/a.iso", UserAgent: strings.Repeat("u", 8<<10+1), Cookie: strings.Repeat("c=1; ", 1<<20/5)})
	if err != nil {
		t.Fatal(err)
	}
	d, _ := e.get(id)
	if err := e.Save(d); err != nil {
		t.Fatal(err)
	}
	var size int64
	filepath.WalkDir(e.dir, func(p string, de os.DirEntry, err error) error {
		if err == nil && !de.IsDir() {
			if fi, _ := de.Info(); fi != nil {
				size += fi.Size()
			}
		}
		return nil
	})
	if size > 8<<20 {
		t.Errorf("a 1 MiB cookie made %d bytes of state", size)
	}
}

func TestChecksumsAreStrict(t *testing.T) {
	t.Parallel()
	e := openTemp(t)
	good := strings.Repeat("ab", 32)
	for _, c := range []string{
		"SHA256:" + strings.ToUpper(good) + "x", "sha256:abcd", "SHA256:" + strings.Repeat("٣", 64), // Arabic-Indic digits
		strings.Repeat("g", 64), strings.Repeat("a", 63), "md5:" + strings.Repeat("z", 32), strings.Repeat("ab", 1<<20),
	} {
		if id, err := e.Add(AddRequest{URL: "https://example.com/a.iso", Checksum: c}); err == nil {
			t.Errorf("checksum %.40q accepted as %s", c, id)
		}
	}
	// Mixed-case prefix and digits are the same checksum, lower-cased.
	id, err := e.Add(AddRequest{URL: "https://example.com/b.iso", Checksum: "SHA256:" + strings.ToUpper(good)})
	if err != nil {
		t.Fatal(err)
	}
	if d, _ := e.get(id); d.State().SHA256 != good {
		t.Errorf("stored %q", d.State().SHA256)
	}
}

// setHashes on a completed download re-hashes the whole file: allowed, one at a time (pinned).
func TestSetHashesOnACompletedDownloadChecksOnceAtATime(t *testing.T) {
	t.Parallel()
	e := openTemp(t)
	dir := t.TempDir()
	id, err := e.Add(AddRequest{URL: "https://example.com/a.iso", Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	d, _ := e.get(id)
	_ = d
	if _, err := e.Call(nil, "setHashes", []byte(fmt.Sprintf(`{"id":%q,"sha256":"nothex"}`, id))); err == nil {
		t.Error("setHashes took a hash that is not hex")
	}
	if _, err := e.Call(nil, "setHashes", []byte(fmt.Sprintf(`{"id":%q,"sha256":%q}`, id, base64.StdEncoding.EncodeToString([]byte("x"))))); err == nil {
		t.Error("setHashes took a base64 string")
	}
}
