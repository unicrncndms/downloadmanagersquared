package engine

import (
	"fmt"
	"strings"
	"testing"

	"downloadmanagersquared/engine/internal/paths"
)

// Metalink files that name hostile files and mirrors (security test ticket 07):
// every mirror is guarded, a name stays in the folder, and a flood makes no downloads.
func TestAMetalinkMirrorIsGuardedAndNamesAreClean(t *testing.T) {
	t.Parallel()
	e, err := open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	e.settings.MaxParallel = 0
	b := []byte(`<metalink xmlns="urn:ietf:params:xml:ns:metalink">
  <file name="..\..\x.exe"><url>http://127.0.0.1/x.exe</url><url>http://[::1]/x.exe</url><url>https://a.example/x.exe</url></file>
  <file name="a/b.iso"><url>https://a.example/b.iso</url></file>
  <file name="invoice` + string(rune(0x202e)) + `fdp.exe"><url>https://a.example/i.exe</url></file>
</metalink>`)
	id, err := e.addMetalink(b, AddRequest{URL: "https://site.example/x.meta4"}, paths.Off)
	if err != nil {
		t.Fatal(err)
	}
	e.updateSnapshot(0)
	names := map[string]bool{}
	for _, o := range e.Snapshot().Downloads {
		names[o.Filename] = true
		if strings.ContainsAny(o.Filename, `/\`) || strings.ContainsRune(o.Filename, rune(0x202e)) {
			t.Errorf("name %q can leave its folder or disguise itself", o.Filename)
		}
	}
	if !names["b.iso"] || len(names) != 3 {
		t.Errorf("names %v", names)
	}
	d, _ := e.get(id)
	for _, m := range d.State().Mirrors {
		if !m.Guard {
			t.Errorf("mirror %s is not guarded: a Metalink may send the first one to the LAN", m.URL)
		}
	}
	if len(d.State().Mirrors) != 3 {
		t.Errorf("mirrors %+v", d.State().Mirrors)
	}
}

func TestAMetalinkFloodMakesNoDownloads(t *testing.T) {
	t.Parallel()
	e, err := open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	e.settings.MaxParallel = 0
	var sb strings.Builder
	sb.WriteString(`<metalink xmlns="urn:ietf:params:xml:ns:metalink">`)
	for i := range 100000 {
		fmt.Fprintf(&sb, `<file name="f%d"><url>https://a.example/f%d</url></file>`, i, i)
	}
	sb.WriteString(`</metalink>`)
	e.updateSnapshot(0)
	before := len(e.Snapshot().Downloads)
	if _, err := e.addMetalink([]byte(sb.String()), AddRequest{URL: "https://site.example/x.meta4"}, paths.Off); err == nil {
		t.Error("a Metalink of 100 000 files was taken")
	}
	e.updateSnapshot(0)
	if n := len(e.Snapshot().Downloads); n != before {
		t.Errorf("%d downloads made", n-before)
	}
}
