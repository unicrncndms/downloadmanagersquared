package engine

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// docs/rpc.md has one table row, | `name` |, for each method of the protocol.
func TestEveryMethodIsInRPCDoc(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile("../../../docs/rpc.md")
	if err != nil {
		t.Fatal(err)
	}
	doc := string(b)
	if i := strings.Index(doc, "## What the engine pushes"); i >= 0 { // its rows are events
		doc = doc[:i]
	}
	for m := range methods {
		if !regexp.MustCompile("(?m)^\\| `" + m + "` \\|").MatchString(doc) {
			t.Errorf("method %q has no row in docs/rpc.md", m)
		}
	}
	// The other way: a row for a method that is gone.
	for _, m := range regexp.MustCompile("(?m)^\\| `(\\w+)` \\|").FindAllStringSubmatch(doc, -1) {
		if _, ok := methods[m[1]]; !ok {
			t.Errorf("docs/rpc.md lists %q, which is not in the methods table", m[1])
		}
	}
}
