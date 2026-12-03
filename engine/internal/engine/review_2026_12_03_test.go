package engine

import (
	"os"
	"path/filepath"
	"testing"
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
