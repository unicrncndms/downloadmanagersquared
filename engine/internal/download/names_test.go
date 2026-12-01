package download

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFinalNameReplacesOnlyTheFileChosen(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.iso"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := finalName("", dir, "a.iso"); got != "a (1).iso" {
		t.Errorf("no choice: %q", got)
	}
	if got := finalName(filepath.Join(dir, "a.iso"), dir, "a.iso"); got != "a.iso" {
		t.Errorf("chosen: %q", got)
	}
	// A chosen file in another folder says nothing about this one.
	if got := finalName(filepath.Join(dir, "other", "a.iso"), dir, "a.iso"); got != "a (1).iso" {
		t.Errorf("other folder: %q", got)
	}
}

func TestNumberedKeepsTarExtensionsTogether(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"linux.tar.xz": "linux (1).tar.xz",
		"a.TAR.GZ":     "a (1).TAR.GZ",
		"movie.mkv":    "movie (1).mkv",
		"noext":        "noext (1)",
		".tar.gz":      " (1).tar.gz",
	} {
		if got := numbered(in, 1); got != want {
			t.Errorf("numbered(%q) = %q, want %q", in, got, want)
		}
	}
}

// The same samples as fmtBytes in extension/test/list.test.js: the unit is picked after rounding.
func TestScaledRoundsBeforeTheUnit(t *testing.T) {
	t.Parallel()
	units := []string{"B", "KB", "MB", "GB", "TB"}
	for _, c := range []struct {
		n    float64
		want string
	}{
		{999999, "1.0 MB"},
		{999949, "1.0 MB"},
		{999499, "999 KB"},
		{99950, "100 KB"},
		{99940, "99.9 KB"},
		{1500, "1.5 KB"},
		{999, "999 B"},
	} {
		if got := Scaled(c.n, units); got != c.want {
			t.Errorf("Scaled(%v) = %q, want %q", c.n, got, c.want)
		}
	}
}
