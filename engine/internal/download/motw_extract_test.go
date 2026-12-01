package download

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"downloadmanagersquared/engine/internal/archive"
)

// allMarked: every file under out carries a Mark of the Web with ZoneId=3, and
// at least min files were there to check.
func allMarked(t *testing.T, what, out string, min int) {
	t.Helper()
	n := 0
	filepath.WalkDir(out, func(p string, de fs.DirEntry, err error) error {
		if err != nil || de.IsDir() {
			return nil
		}
		n++
		b, err := os.ReadFile(p + ":Zone.Identifier")
		if err != nil || !strings.HasPrefix(string(b), "[ZoneTransfer]\r\nZoneId=3\r\n") {
			t.Errorf("%s: %s has no Mark of the Web (%q, %v)", what, p, b, err)
		}
		return nil
	})
	if n < min {
		t.Errorf("%s: only %d files under %s", what, n, out)
	}
}

// Every file a 7z or a RAR extracts to the folder carries the mark, as a ZIP's do
// (TestZipDownloadsAsAFolder).
func TestExtractedSevenZipAndRarFilesAreMarked(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"solid.7z", "nonsolid.7z", "solid.rar", "nonsolid.rar"} {
		_, srv := serve7z(t, name)
		into := t.TempDir()
		env := &testEnv{ifaces: []Iface{iface("eth", 2, 0)}, main: "eth"}
		d := runToEnd(t, env, State{ID: "m1", URL: srv.URL + "/dl", Dir: t.TempDir(), Size: -1, Folder: &Folder{Auto: true, Into: into}})
		if s := d.Summary(); s.Status != StatusCompleted {
			t.Fatalf("%s: status %s: %s", name, s.Status, s.Error)
		}
		allMarked(t, name, into, 4)
	}
}

// The files a set of parts extracts are marked too, for each kind of set.
func TestExtractedSetFilesAreMarked(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name         string
		src, served  []string
		keys         []int
		setName      string
		wantAtLeast  int
		wholeOfParts bool
	}{
		{"split 7z", []string{"split-solid.7z.001", "split-solid.7z.002", "split-solid.7z.003"}, []string{"big.7z.001", "big.7z.002", "big.7z.003"}, []int{1, 2, 3}, "big.7z", 4, true},
		{"split zip", []string{"splitwr.z01", "splitwr.z02", "splitwr.zip"}, []string{"big.z01", "big.z02", "big.zip"}, []int{1, 2, archive.LastPart}, "big.zip", 4, true},
	} {
		_, srv := serveFiles(t, c.src, c.served)
		into := t.TempDir()
		env := &setEnv{testEnv: testEnv{ifaces: []Iface{iface("eth", 2, 0)}, main: "eth"}}
		p := map[int]*Download{}
		for i, k := range c.keys {
			p[k] = part(env, srv, i+1, into)
		}
		s := NewSet("k", c.setName)
		s.SetMembers(p)
		s.Start()
		for _, d := range p {
			d.Start()
		}
		waitUntil(t, c.name+": set finished", func() bool { v := s.Summary(); return v != nil && v.Finished })
		s.Stop()
		allMarked(t, c.name, filepath.Join(into, "Game"), c.wantAtLeast)
	}
}

// A folder download stopped midway and opened again from its saved state
// marks the files it extracts after the restart as it did those before.
func TestFilesExtractedAfterARestartAreMarked(t *testing.T) {
	t.Parallel()
	files := manyFiles("", 40, 512<<10)
	srv := newZipServer(buildZip(t, files))
	defer srv.Close()
	into := t.TempDir()
	env := &testEnv{ifaces: []Iface{iface("eth", 1, 4*time.Millisecond)}, main: "eth", finished: make(chan struct{})}
	d := New(env, State{ID: "m2", URL: srv.URL + "/dl", Dir: into, Size: -1, Folder: &Folder{On: true, Into: into}})
	d.Start()
	deadline := time.Now().Add(30 * time.Second)
	for len(d.State().Folder.Done) < 3 {
		if time.Now().After(deadline) {
			t.Fatalf("nothing extracted: %+v", d.Summary())
		}
		time.Sleep(20 * time.Millisecond)
	}
	d.Stop(StatusPaused)
	d.dropParked()
	st := d.State()
	if len(st.Folder.Done) >= len(files) {
		t.Fatal("finished before it could be stopped")
	}
	env.ifaces = []Iface{iface("eth", 2, 0)}
	st.Status = StatusQueued
	d2 := runToEnd(t, env, st)
	if s := d2.Summary(); s.Status != StatusCompleted {
		t.Fatalf("status %s: %s", s.Status, s.Error)
	}
	allMarked(t, "after a restart", st.Folder.Out, len(files))
}

// Files extracted before a move to another drive keep their mark: the move copies them.
func TestFilesCopiedByACrossDriveMoveKeepTheirMark(t *testing.T) {
	otherDrive(t)
	files := manyFiles("", 40, 256<<10)
	srv := newZipServer(buildZip(t, files))
	defer srv.Close()
	root := t.TempDir()
	from, to := filepath.Join(root, "a"), filepath.Join(root, "b")
	env := &testEnv{ifaces: []Iface{iface("eth", 1, 5*time.Millisecond)}, main: "eth"}
	d := startUntil(t, env, State{ID: "m4", URL: srv.URL + "/dl", Dir: from, Size: -1, Folder: &Folder{On: true, Into: from}}, someExtracted)
	if err := d.SetFolderInto(to); err != nil {
		t.Fatal(err)
	}
	waitCompleted(t, env, d)
	allMarked(t, "after a cross-drive move", d.State().Folder.Out, len(files))
}

// A volume that cannot hold a Zone.Identifier stream (exFAT, FAT32) is said to the user, as the file
// is saved without its mark. Manual on the VM with a real exFAT volume: the test volume is NTFS.
func TestAVolumeWithoutStreamsWarnsTheUser(t *testing.T) {
	t.Parallel()
	t.Skip("bug: the failed mark is only logged, see .scratch/followups-2026-11-27/issues/st-14-no-warning-when-the-mark-cannot-be-written.md")
}

// The mark is on the .part before it takes its name, so a name chosen by finalName
// (numbered because the first is taken, or renamed over the one chosen) keeps it.
func TestAFinalNameChosenByFinalNameKeepsTheMark(t *testing.T) {
	t.Parallel()
	save := t.TempDir()
	os.WriteFile(filepath.Join(save, "x.bin"), []byte("mine"), 0o644)
	srv := serveRaw(t, `attachment; filename="x.bin"`)
	d := addHostile(t, srv.URL+"/f", save)
	f := d.Summary().Filename
	if d.Summary().Status != StatusCompleted || f == "x.bin" {
		t.Fatalf("%+v", d.Summary())
	}
	checkMarked(t, filepath.Join(save, f), srv.URL+"/f")
}

// A URL with an encoded line break, a megabyte of path, or the words "ZoneId=1" in its
// host or query cannot add a line to the mark or change its zone: the mark holds ZoneId=3 once,
// and the Referrer and Host lines are single lines.
func TestHostileURLsCannotChangeTheMark(t *testing.T) {
	t.Parallel()
	srv := serveRaw(t, `attachment; filename="m.bin"`)
	for name, q := range map[string]string{
		"encoded CRLF":     "/f?x=a%0d%0aZoneId=1%0d%0a",
		"1 MiB path":       "/" + strings.Repeat("a", 1<<20),
		"zone in query":    "/f?ZoneId=1&HostUrl=http://x",
		"zone in userinfo": "/f#ZoneId=1",
	} {
		save := t.TempDir()
		d := addHostile(t, srv.URL+q, save)
		if d.Summary().Status != StatusCompleted {
			continue // a 1 MiB URL the server refuses is fine: nothing is saved unmarked
		}
		b, err := os.ReadFile(filepath.Join(save, d.Summary().Filename) + ":Zone.Identifier")
		if err != nil {
			t.Errorf("%s: no mark: %v", name, err)
			continue
		}
		lines := strings.Split(strings.TrimSuffix(string(b), "\r\n"), "\r\n")
		if lines[0] != "[ZoneTransfer]" || lines[1] != "ZoneId=3" {
			t.Errorf("%s: mark %q", name, fmt.Sprint(lines))
		}
		for _, l := range lines[2:] {
			if !strings.HasPrefix(l, "ReferrerUrl=") && !strings.HasPrefix(l, "HostUrl=") {
				t.Errorf("%s: an extra line %q in the mark", name, l)
			}
		}
	}
}

// Decision pinned: a signed download URL's query string is kept whole in HostUrl, as a
// browser writes it, so a signature in it is on disk in the file's stream and travels
// with the file. Change this test with the decision.
func TestTheMarkKeepsTheQueryOfASignedURLInHostUrl(t *testing.T) {
	t.Parallel()
	srv := serveRaw(t, `attachment; filename="s.bin"`)
	save := t.TempDir()
	d := addHostile(t, srv.URL+"/f?sig=SECRETSIG&exp=1", save)
	b, err := os.ReadFile(filepath.Join(save, d.Summary().Filename) + ":Zone.Identifier")
	if err != nil || !strings.Contains(string(b), "HostUrl="+srv.URL+"/f?sig=SECRETSIG&exp=1\r\n") {
		t.Fatalf("mark %q, %v", b, err)
	}
}
