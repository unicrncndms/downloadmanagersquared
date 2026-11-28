package engine

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"downloadmanagersquared/engine/internal/download"
)

// open on a type Windows runs asks first (winutil.Dialog); Cancel opens nothing, a plain file opens without asking.
func TestOpenOnProgramTypesAsksFirst(t *testing.T) {
	var opened, asked []string
	answer := false
	oldO, oldC := openFile, confirmRun
	openFile = func(p string) error { opened = append(opened, p); return nil }
	confirmRun = func(name string) bool { asked = append(asked, name); return answer }
	t.Cleanup(func() { openFile, confirmRun = oldO, oldC })
	e, err := open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	call := func(i int, name string) {
		id := fmt.Sprintf("x%d", i)
		e.queue.Add(download.New(e, download.State{ID: id, URL: "https://x.test/" + name, Dir: t.TempDir(), Filename: name, Size: 3,
			Probed: true, Status: download.StatusCompleted, Finished: time.Now()}))
		raw, _ := json.Marshal(idParams{ID: id})
		if _, err := e.Call(nil, "open", raw); err != nil {
			t.Fatal(err)
		}
	}
	exts := []string{".exe", ".msi", ".bat", ".cmd", ".ps1", ".vbs", ".js", ".hta", ".scr", ".lnk", ".url", ".com", ".pif", ".jar", ".wsf", ".cpl", ".EXE"}
	for i, ext := range exts {
		call(i, "f"+ext)
	}
	if len(opened) != 0 || len(asked) != len(exts) {
		t.Fatalf("Cancel: opened %v, asked %d of %d", opened, len(asked), len(exts))
	}
	answer = true
	call(100, "f.exe")
	if len(opened) != 1 {
		t.Fatalf("Run: opened %v", opened)
	}
	asked = nil
	call(101, "f.pdf")
	if len(opened) != 2 || len(asked) != 0 {
		t.Fatalf("a pdf: opened %v, asked %v", opened, asked)
	}
}
