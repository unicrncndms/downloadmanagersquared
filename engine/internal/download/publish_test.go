package download

import (
	"os"
	"path/filepath"
	"testing"
)

// Ticket 76: a file that arrives after the final name was picked survives.
func TestPublishNeverReplacesAnotherFile(t *testing.T) {
	dir := t.TempDir()
	part := filepath.Join(dir, "a.iso"+partSuffix)
	os.WriteFile(part, []byte("mine"), 0o644)
	raceOnce(t, dir, "a.iso", "other")
	final, err := publish(part, dir, "a.iso", "")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(final) != "a (1).iso" || mustRead(t, final) != "mine" || mustRead(t, filepath.Join(dir, "a.iso")) != "other" {
		t.Fatalf("published %q", final)
	}
}

// The user's Replace choice still replaces.
func TestPublishReplacesWhenChosen(t *testing.T) {
	dir := t.TempDir()
	part := filepath.Join(dir, "a.iso"+partSuffix)
	os.WriteFile(part, []byte("mine"), 0o644)
	os.WriteFile(filepath.Join(dir, "a.iso"), []byte("old"), 0o644)
	final, err := publish(part, dir, "a.iso", filepath.Join(dir, "a.iso"))
	if err != nil || mustRead(t, final) != "mine" {
		t.Fatalf("%v %q", err, final)
	}
}

// Ticket 76: a kept Set part is published the same way.
func TestKeepPartNeverReplacesAnotherFile(t *testing.T) {
	dir := t.TempDir()
	d := &Download{st: State{ID: "x", Dir: dir, Filename: "a.part1.rar"}}
	os.WriteFile(d.partPath(), []byte("mine"), 0o644)
	raceOnce(t, dir, "a.part1.rar", "other")
	d.keepPart(d.partPath())
	if mustRead(t, filepath.Join(dir, "a.part1.rar")) != "other" || mustRead(t, filepath.Join(dir, d.st.Filename)) != "mine" {
		t.Fatalf("name %q", d.st.Filename)
	}
}
