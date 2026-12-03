package engine

import (
	"os"
	"path/filepath"
	"testing"

	"downloadmanagersquared/engine/internal/paths"
)

// Ticket 11: a null interface record in settings.json must not stop the engine from starting.
func TestReview11NullInterfaceStartup(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"interfaces":{"Ethernet":null}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("open panicked on a null interface record: %v", r)
		}
	}()
	e, err := open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	e.Shutdown()
}

// Ticket 20: Finished for a group member after every member left the queue must not panic.
func TestReview20RemovedGroupFinish(t *testing.T) {
	e, err := open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	e.settings.MaxParallel = 0
	b := []byte(`<metalink xmlns="urn:ietf:params:xml:ns:metalink">
  <file name="a.iso"><url>https://a.example/a.iso</url></file>
  <file name="b.iso"><url>https://a.example/b.iso</url></file>
</metalink>`)
	id, err := e.addMetalink(b, AddRequest{URL: "https://site.example/x.meta4"}, paths.Off)
	if err != nil {
		t.Fatal(err)
	}
	d, err := e.get(id)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, j := range e.queue.List() {
		ids = append(ids, j.Summary().ID)
	}
	e.RemoveMany(ids, false)
	if n := len(e.queue.List()); n != 0 {
		t.Fatalf("%d left in the queue", n)
	}
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("Finished panicked with an empty group: %v", r)
		}
	}()
	e.Finished(d)
}
