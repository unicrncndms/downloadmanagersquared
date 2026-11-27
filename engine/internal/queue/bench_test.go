package queue

import (
	"fmt"
	"path/filepath"
	"testing"

	"downloadmanagersquared/engine/internal/atomicfile"
	"downloadmanagersquared/engine/internal/download"
)

// BenchmarkNewLoad loads 20,000 entries that all have a place in order.json.
func BenchmarkNewLoad(b *testing.B) {
	dir := b.TempDir()
	var loaded []Entry
	var ids []string
	for i := range 20000 {
		id := fmt.Sprintf("%036d", i)
		loaded = append(loaded, &fake{id: id, status: download.StatusPaused})
		ids = append(ids, id)
	}
	if err := atomicfile.WriteJSON(filepath.Join(dir, "order.json"), ids); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for range b.N {
		New(dir, loaded)
	}
}

// BenchmarkSave writes 20 dirty entries: one atomic file each.
func BenchmarkSave(b *testing.B) {
	q := New(b.TempDir(), nil)
	var ids []string
	for i := range 20 {
		f := &fake{id: fmt.Sprintf("d%d", i), status: download.StatusPaused}
		q.Add(f)
		ids = append(ids, f.id)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		for _, id := range ids {
			q.MarkDirty(id)
		}
		q.Save()
	}
}
