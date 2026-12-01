package main

import (
	"os"
	"path/filepath"
	"testing"
)

// The committed extension/lib/suffixes.js is what the generator writes now;
// when this fails, run build.ps1 (or `go run ./cmd/gen-suffixes` in engine/) and commit the file.
func TestSuffixesJSIsCurrent(t *testing.T) {
	t.Parallel()
	want, err := generate()
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join("..", "..", "..", "extension", "lib", "suffixes.js"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Fatal("extension/lib/suffixes.js is stale: run build.ps1 or `go run ./cmd/gen-suffixes` in engine/")
	}
}
