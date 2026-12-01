package ipc

import (
	"strings"
	"testing"
	"time"

	"github.com/Microsoft/go-winio"

	"downloadmanagersquared/engine/internal/winutil"
)

// A client only ever dials the local pipe namespace: the name has no host part,
// so no SMB connection is possible (the remote form is \\host\pipe\...).
func TestThePipeNameIsLocalOnly(t *testing.T) {
	t.Parallel()
	name, err := PipeName()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(name, `\\.\pipe\`) {
		t.Fatalf("pipe name %q is not in the local namespace", name)
	}
}

// A same-user process that holds the name first and answers hello is dialled as
// if it were the engine: Dial checks the server's user, not its image.
func TestDialRefusesASquatterThatIsNotTheEngineImage(t *testing.T) {
	testPipe(t)
	sid, _ := winutil.CurrentUserSID()
	ln, err := winio.ListenPipe(pipePrefix+sid, nil) // the squatter, a plain pipe
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Write([]byte(`{"id":1,"result":"squatter"}` + "\n"))
			c.Close()
		}
	}()
	if ln2, err := Listen(); err == nil {
		ln2.Close()
		t.Fatal("the engine listens on a name a squatter holds")
	}
	// The squatter is this test process, so name an engine image elsewhere.
	engineImage = func() (string, error) { return `C:\Program Files\DMS\dms-engine.exe`, nil }
	if c, err := Dial(time.Second); err == nil {
		c.Close()
		t.Fatal("dialled a same-user process that is not the engine image")
	}
}
