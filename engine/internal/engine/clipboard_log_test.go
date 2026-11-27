package engine

import (
	"bytes"
	"log"
	"strings"
	"testing"
)

// Adding what the tray took from the clipboard writes nothing of the link's
// login to the log.
func TestAddingAClipboardLinkWithALoginLogsNoPassword(t *testing.T) {
	var logged bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&logged)
	defer log.SetOutput(prev)
	e, err := open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	e.settings.MaxParallel = 0
	for _, l := range []string{"http://me:hunter2@files.example/f.iso", "ftp://me:hunter2@files.example/g.iso"} {
		if _, _, err := e.AddUnlessKnown(AddRequest{URL: l}); err != nil {
			t.Fatal(err)
		}
	}
	if strings.Contains(logged.String(), "hunter2") {
		t.Fatalf("the log holds the password:\n%s", logged.String())
	}
}
