package torrent

import (
	"bytes"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	atorrent "github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"

	"downloadmanagersquared/engine/internal/download"
)

// torrentOf is a .torrent holding info, written as the hostile writer chose.
func torrentOf(t *testing.T, info map[string]any, extra ...string) []byte {
	t.Helper()
	b, err := bencode.Marshal(map[string]any{"info": info})
	if err != nil {
		t.Fatal(err)
	}
	return append(b, strings.Join(extra, "")...)
}

func pieces(n int) string { return strings.Repeat("x", 20*n) }

// A hostile .torrent is refused, or read as something bounded: the whole
// parse takes no more than a moment and never panics.
func TestHostileTorrentFilesAreRefusedOrBounded(t *testing.T) {
	t.Parallel()
	deep := strings.Repeat("l", 100000) + strings.Repeat("e", 100000)
	for name, c := range map[string]struct {
		file    []byte
		refused bool // else read as it says, which the checks below bound
	}{
		"piece length 0":   {torrentOf(t, map[string]any{"name": "a", "length": 10, "piece length": 0, "pieces": pieces(1)}), true},
		"piece length -1":  {torrentOf(t, map[string]any{"name": "a", "length": 10, "piece length": -1, "pieces": pieces(1)}), true},
		"no pieces":        {torrentOf(t, map[string]any{"name": "a", "length": 10, "piece length": 16384, "pieces": ""}), true},
		"no data":          {torrentOf(t, map[string]any{"name": "a", "length": 0, "piece length": 16384, "pieces": pieces(1)}), true},
		"negative length":  {torrentOf(t, map[string]any{"name": "a", "length": -5, "piece length": 16384, "pieces": pieces(1)}), true},
		"not an info dict": {[]byte("d4:infoi5ee"), true},
		"bencode 10^5 deep": {append([]byte("d4:infod4:name1:a6:lengthi10e12:piece lengthi16384e6:pieces20:"+pieces(1)+"e4:junk"),
			[]byte(deep+"e")...), false},
	} {
		start := time.Now()
		_, _, err := ParseFile(c.file)
		if c.refused && err == nil {
			t.Errorf("%s: accepted", name)
		}
		if d := time.Since(start); d > 5*time.Second {
			t.Errorf("%s: took %v", name, d)
		}
	}
}

// What a hostile info says about its size is read as it says: a 1 PiB total, a
// piece length of 1 byte or 2^40, 10^5 files, both length and files.
// Nothing checks it against the disk here (see TestATorrentLargerThanTheFreeSpaceIsRefused),
// so this pins that the numbers parse without overflow, and what the total is.
func TestHostileInfoSizesParseWithoutOverflow(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		info  map[string]any
		total int64
	}{
		"1 PiB in one file": {map[string]any{"name": "a", "length": int64(1) << 50, "piece length": int64(1) << 40, "pieces": pieces(1)}, 1 << 50},
		"piece length 1":    {map[string]any{"name": "a", "length": 100, "piece length": 1, "pieces": pieces(100)}, 100},
		"piece length 2^40": {map[string]any{"name": "a", "length": 100, "piece length": int64(1) << 40, "pieces": pieces(1)}, 100},
		"length and files": {map[string]any{"name": "a", "length": 7, "piece length": 16384, "pieces": pieces(1),
			"files": []any{map[string]any{"length": 3, "path": []any{"x"}}}}, 3},
	} {
		_, info, err := ParseFile(torrentOf(t, c.info))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		var inf metainfo.Info
		if err := bencode.Unmarshal(info, &inf); err != nil {
			t.Fatal(err)
		}
		if inf.TotalLength() != c.total {
			t.Errorf("%s: total %d, want %d", name, inf.TotalLength(), c.total)
		}
	}
}

// manyFilesLimit is longer under the race detector, see race_test.go.
var manyFilesLimit = 10 * time.Second

// 10^5 files parse in a moment and every one of their disk paths stays under the
// save folder. (10^6 do not reach here: the engine refuses a .torrent over 16 MiB,
// see TestATorrentFileOverTheSizeCapIsRefused in the engine package.)
func TestAHundredThousandFilesStayInTheSaveFolder(t *testing.T) {
	t.Parallel()
	files := make([]any, 100000)
	for i := range files {
		files[i] = map[string]any{"length": 1, "path": []any{"d", "f" + string(rune('a'+i%26)) + strings.Repeat("0", i%7)}}
	}
	start := time.Now()
	_, raw, err := ParseFile(torrentOf(t, map[string]any{"name": "pack", "piece length": 16384, "pieces": pieces(7), "files": files}))
	if err != nil {
		t.Fatal(err)
	}
	var inf metainfo.Info
	if err := bencode.Unmarshal(raw, &inf); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "save")
	for i, p := range diskPaths(dir, diskName(&inf), &inf) {
		if rel, err := filepath.Rel(dir, p); err != nil || !filepath.IsLocal(rel) {
			t.Fatalf("file %d at %q leaves the save folder", i, p)
		}
	}
	if d := time.Since(start); d > manyFilesLimit {
		t.Errorf("took %v, the limit is %v", d, manyFilesLimit)
	}
}

// Whatever names a hostile info gives, each file's disk path is under the save
// folder (or "": the storage then refuses to open it), holds no ':' that would
// name an alternate data stream, and no character that reorders what is shown.
func TestHostileNamesStayInTheSaveFolderAndPlain(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "save")
	for name, info := range map[string]*metainfo.Info{
		"bidi in a file":   {Name: "p", Files: []metainfo.FileInfo{{Path: []string{"evil\u202efdp.exe"}}}},
		"bidi isolate":     {Name: "p", Files: []metainfo.FileInfo{{Path: []string{"a\u2066b.exe"}}}},
		"bidi in the name": {Name: "x\u202eexe.pdf", Length: 1},
		"stream":           {Name: "p", Files: []metainfo.FileInfo{{Path: []string{"host.txt:evil.exe"}}, {Path: []string{"a", "b:$DATA"}}}},
		"stream as name":   {Name: "C:\\x:y", Length: 1},
		"dotdot":           {Name: "p", Files: []metainfo.FileInfo{{Path: []string{"..", "..", "evil.exe"}}, {Path: []string{"."}}, {Path: []string{"a", "..", ".."}}}},
		"dotdot as name":   {Name: "..", Length: 1},
		"separators":       {Name: `..\..\x`, Files: []metainfo.FileInfo{{Path: []string{`a\..\..\b`, "c/../../d"}}}},
		"absolute":         {Name: "p", Files: []metainfo.FileInfo{{Path: []string{`C:\Windows\x.dll`}}, {Path: []string{`\\server\share\x`}}, {Path: []string{`\\?\C:\x`}}}},
		"device names":     {Name: "CON", Files: []metainfo.FileInfo{{Path: []string{"NUL.txt"}}, {Path: []string{"COM1 .txt"}}, {Path: []string{"aux."}}}},
		"nul and control":  {Name: "p", Files: []metainfo.FileInfo{{Path: []string{"a\x00b.exe"}}, {Path: []string{"a\r\nb"}}}},
		"trailing dots":    {Name: "p", Files: []metainfo.FileInfo{{Path: []string{"x.exe. . "}}}},
		"empty parts":      {Name: "p", Files: []metainfo.FileInfo{{Path: []string{"", ""}}, {Path: nil}}},
		"no name":          {Files: []metainfo.FileInfo{{Path: []string{"..", "x"}}}},
		"8.3 and long":     {Name: "PROGRA~1", Files: []metainfo.FileInfo{{Path: []string{strings.Repeat("é", 300)}}}},
	} {
		for i, p := range diskPaths(dir, diskName(info), info) {
			if p == "" {
				continue
			}
			rel, err := filepath.Rel(dir, p)
			if err != nil || !filepath.IsLocal(rel) {
				t.Errorf("%s, file %d: %q leaves the save folder", name, i, p)
			}
			if strings.ContainsRune(rel, ':') || bytes.ContainsAny([]byte(rel), "\x00\r\n") || strings.ContainsAny(rel, "\u202a\u202b\u202c\u202d\u202e\u2066\u2067\u2068\u2069") {
				t.Errorf("%s, file %d: %q holds a stream mark, a control or a direction character", name, i, rel)
			}
		}
	}
	if got := diskName(&metainfo.Info{Name: "x\u202eexe.pdf"}); strings.ContainsRune(got, '\u202e') {
		t.Errorf("the torrent's name keeps U+202E: %q", got)
	}
}

// The name a magnet's dn gives (what Summary and the notifications show, and the
// folder or file it saves as) holds no path separator, no control or direction
// character, and is cut to a length Windows takes.
func TestMagnetNameIsSanitisedForSummaryAndDisk(t *testing.T) {
	t.Parallel()
	hash := strings.Repeat("ab", 20)
	for _, dn := range []string{`..\..\evil.exe`, "../../evil", "evil\u202efdp.exe", "a\r\nb", "x.exe . ", "CON", strings.Repeat("é", 400), ".."} {
		s := &Session{}
		tor, err := s.Add(State{ID: "n", Magnet: download.Secret("magnet:?xt=urn:btih:" + hash + "&dn=" + url.QueryEscape(dn))})
		if err != nil {
			t.Fatal(err)
		}
		name := tor.Summary().Filename
		if strings.ContainsAny(name, "/\\\r\n\u202e") || name == ".." || name == "." || len(name) > 200 || strings.HasSuffix(name, " ") || strings.HasSuffix(name, ".") {
			t.Errorf("dn %q gives name %q", dn, name)
		}
	}
}

// A magnet with 10^4 trackers is limited to a handful, and so is a .torrent: every
// tracker is announced to and a udp:// one is looked up first, so the list is a way
// to make the engine flood the user's DNS and a victim's tracker.
func TestAMagnetWithTenThousandTrackersIsLimited(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	b.WriteString("magnet:?xt=urn:btih:" + strings.Repeat("ab", 20))
	for i := range 5000 { // net/url refuses more than 10000 query parameters
		b.WriteString("&tr=" + url.QueryEscape(fmt.Sprintf("udp://t%d.example:80/announce", i)))
	}
	spec, err := atorrent.TorrentSpecFromMagnetUri(b.String())
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, tier := range capTrackers(spec.Trackers) {
		n += len(tier)
	}
	if n != maxTrackers {
		t.Fatalf("%d trackers kept, want %d", n, maxTrackers)
	}
}

// A torrent larger than the free space of its folder's drive is refused with a message
// before it starts, as an HTTP download is.
func TestATorrentLargerThanTheFreeSpaceIsRefused(t *testing.T) {
	old := freeSpace
	t.Cleanup(func() { freeSpace = old })
	freeSpace = func(string) (int64, error) { return 1 << 30, nil }
	if msg := spaceShort(`C:\dl`, 2<<30); !strings.Contains(msg, "Not enough space") {
		t.Errorf("a 2 GiB torrent on 1 GiB free: %q", msg)
	}
	if msg := spaceShort(`C:\dl`, 1<<29); msg != "" {
		t.Errorf("a 512 MiB torrent on 1 GiB free: %q", msg)
	}
}

// A torrent from a private window has no state file: Saved gives the queue no kind.
func TestAPrivateTorrentIsNotSaved(t *testing.T) {
	t.Parallel()
	if kind, _ := (&Torrent{st: State{ID: "t", Private: true}}).Saved(); kind != "" {
		t.Fatalf("private torrent saved as %q", kind)
	}
	if kind, _ := (&Torrent{st: State{ID: "t"}}).Saved(); kind != "torrents" {
		t.Fatalf("torrent saved as %q", kind)
	}
}
