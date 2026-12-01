package engine

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The STUN query leaves only when the user clicks "Test if they are separate
// lines": PublicIP has one caller (CheckLines), CheckLines one (the checkLines
// RPC, which the two buttons call; extension/test/privacy-outbound.test.js),
// and StunServer is named nowhere else.
func TestTheSTUNQueryHasOneCaller(t *testing.T) {
	t.Parallel()
	count := map[string][]string{}
	filepath.WalkDir(filepath.Join("..", "..", "cmd"), func(p string, d fs.DirEntry, err error) error { return scan(p, d, err, count) })
	filepath.WalkDir(filepath.Join(".."), func(p string, d fs.DirEntry, err error) error { return scan(p, d, err, count) })
	want := map[string][]string{
		".PublicIP(":       {"engine/interfaces.go"},
		".CheckLines(":     {"engine/api.go"},
		"netif.StunServer": {"engine/api.go"},
	}
	for k, w := range want {
		if strings.Join(count[k], ",") != strings.Join(w, ",") {
			t.Errorf("%s is used in %v, want %v: a new use is a new outbound flow", k, count[k], w)
		}
	}
}

func scan(p string, d fs.DirEntry, err error, count map[string][]string) error {
	if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
		return nil
	}
	b, _ := os.ReadFile(p)
	rel := filepath.ToSlash(p)
	rel = strings.TrimPrefix(strings.TrimPrefix(rel, "../../"), "../")
	for _, k := range []string{".PublicIP(", ".CheckLines(", "netif.StunServer"} {
		if strings.Contains(string(b), k) {
			count[k] = append(count[k], rel)
		}
	}
	return nil
}
