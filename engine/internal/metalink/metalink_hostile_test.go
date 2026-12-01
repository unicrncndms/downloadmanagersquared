package metalink

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// Hostile Metalink files (security test ticket 07): what a file from anyone
// may ask for is bounded, and the parser neither expands nor recurses without limit.

const head = `<metalink xmlns="urn:ietf:params:xml:ns:metalink">`

func TestAHugeNumberOfFilesIsRefused(t *testing.T) {
	t.Parallel()
	var sb strings.Builder
	sb.WriteString(head)
	for i := range 100000 {
		fmt.Fprintf(&sb, `<file name="f%d"><url>https://a.example/f%d</url></file>`, i, i)
	}
	sb.WriteString(`</metalink>`)
	if files, err := Parse([]byte(sb.String())); err == nil || len(files) != 0 {
		t.Fatalf("%d files taken, err %v; want a refusal", len(files), err)
	}
}

func TestASizeThatCannotBeRealIsRefused(t *testing.T) {
	t.Parallel()
	for _, size := range []string{"9223372036854775807", "1125899906842625"} { // 2^63-1, 2^50+1
		doc := head + `<file name="a"><size>` + size + `</size><url>https://a.example/a</url></file></metalink>`
		if _, err := Parse([]byte(doc)); err == nil {
			t.Errorf("size %s taken", size)
		}
	}
	if fs, err := Parse([]byte(head + `<file name="a"><size>-5</size><url>https://a.example/a</url></file></metalink>`)); err != nil || fs[0].Size != 0 {
		t.Errorf("a negative size: %+v, %v; want 0 (unknown)", fs, err)
	}
}

func TestAnEntityBombIsNotExpanded(t *testing.T) {
	t.Parallel()
	doc := `<?xml version="1.0"?><!DOCTYPE metalink [<!ENTITY a "aaaaaaaaaa"><!ENTITY b "&a;&a;&a;&a;&a;&a;&a;&a;&a;&a;"><!ENTITY c "&b;&b;&b;&b;&b;&b;&b;&b;&b;&b;"><!ENTITY d "&c;&c;&c;&c;&c;&c;&c;&c;&c;&c;">]>` +
		head + `<file name="&d;"><url>https://a.example/&d;</url></file></metalink>`
	start := time.Now()
	files, _ := Parse([]byte(doc)) // an error or the literal text are both fine
	if time.Since(start) > time.Second {
		t.Fatalf("took %v", time.Since(start))
	}
	for _, f := range files {
		if len(f.Name) > 100 || len(strings.Join(f.URLs, "")) > 1000 {
			t.Fatalf("an entity was expanded: %d byte name", len(f.Name))
		}
	}
}

func TestDeeplyNestedElementsAreAnErrorOrIgnored(t *testing.T) {
	t.Parallel()
	deep := head + `<file name="a"><url>https://a.example/a</url>` + strings.Repeat("<x>", 10000) + strings.Repeat("</x>", 10000) + `</file></metalink>`
	done := make(chan struct{})
	go func() {
		defer close(done)
		Parse([]byte(deep)) // a stack overflow would kill the test binary
		Parse([]byte(strings.Repeat("<metalink>", 10000)))
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("still parsing after 5 s")
	}
}

func TestAnOverlongURLIsLeftOut(t *testing.T) {
	t.Parallel()
	long := `<url>https://a.example/` + strings.Repeat("a", 1<<20) + `</url>`
	fs, err := Parse([]byte(head + `<file name="a">` + long + `<url>https://b.example/a</url></file></metalink>`))
	if err != nil || len(fs[0].URLs) != 1 || fs[0].URLs[0] != "https://b.example/a" {
		t.Fatalf("%+v, %v; want only the short mirror", fs, err)
	}
	if _, err := Parse([]byte(head + `<file name="a">` + long + `</file></metalink>`)); err == nil {
		t.Error("a file whose only mirror is 1 MiB long was taken")
	}
}

// The same hash type given twice: the last one wins. Pinned, not chosen: a
// Metalink that gives two values is hostile or broken either way.
func TestTheSameHashTwiceTheLastWins(t *testing.T) {
	t.Parallel()
	a, b := strings.Repeat("a", 64), strings.Repeat("b", 64)
	doc := head + `<file name="a"><hash type="sha-256">` + a + `</hash><hash type="sha-256">` + b + `</hash><url>https://a.example/a</url></file></metalink>`
	fs, err := Parse([]byte(doc))
	if err != nil || fs[0].SHA256 != b {
		t.Fatalf("%+v, %v; want the last (%s)", fs, err, b)
	}
}

// Parse keeps every http(s) mirror, loopback and LAN ones too: refusing a
// private address is the connection's job (netif.WithGuard, set for each mirror
// by the engine, see engine TestAMetalinkMirrorIsGuardedAndNamesAreClean).
func TestPrivateMirrorsAreStillListedForTheGuardToRefuse(t *testing.T) {
	t.Parallel()
	doc := head + `<file name="a"><url>http://127.0.0.1/a</url><url>http://[::1]/a</url><url>http://10.0.0.1/a</url></file></metalink>`
	fs, err := Parse([]byte(doc))
	if err != nil || len(fs[0].URLs) != 3 {
		t.Fatalf("%+v, %v", fs, err)
	}
}
