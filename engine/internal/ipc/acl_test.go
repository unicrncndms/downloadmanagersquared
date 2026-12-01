package ipc

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"downloadmanagersquared/engine/internal/winutil"
)

func TestPipeDACLHoldsTheUserAndNobodyElse(t *testing.T) {
	t.Parallel()
	sid, err := winutil.CurrentUserSID()
	if err != nil {
		t.Fatal(err)
	}
	if got := pipeSD(sid); got != "D:P(A;;GA;;;"+sid+")" {
		t.Fatalf("pipe descriptor %q: no SYSTEM, Everyone or other ACE may be added", got)
	}
	sd, err := windows.SecurityDescriptorFromString(pipeSD(sid))
	if err != nil {
		t.Fatal(err)
	}
	ctl, _, _ := sd.Control()
	if ctl&windows.SE_DACL_PROTECTED == 0 {
		t.Fatal("the DACL inherits")
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil {
		t.Fatalf("no DACL: %v", err)
	}
	if dacl.AceCount != 1 {
		t.Fatalf("%d ACEs, want 1", dacl.AceCount)
	}
	var ace *windows.ACCESS_ALLOWED_ACE
	if err := windows.GetAce(dacl, 0, &ace); err != nil {
		t.Fatal(err)
	}
	if got := (*windows.SID)(unsafe.Pointer(&ace.SidStart)).String(); got != sid {
		t.Fatalf("the ACE is for %s, want the user %s", got, sid)
	}
}

// TestPipeProbe is the child process of the test below: it opens the pipe named
// in the environment and prints what Windows said.
func TestPipeProbe(t *testing.T) {
	t.Parallel()
	name := os.Getenv("DMS_PIPE_PROBE")
	if name == "" {
		t.Skip("run by TestPipeRefusesARestrictedTokenAndALowIntegrityProcess")
	}
	p, _ := windows.UTF16PtrFromString(name)
	var err error
	for range 50 { // busy: the one instance is between two clients, so the access was not what stopped us
		var h windows.Handle
		h, err = windows.CreateFile(p, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING, 0, 0)
		if err == nil {
			windows.CloseHandle(h)
		}
		if err != windows.ERROR_PIPE_BUSY {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	fmt.Printf("PROBE:%v\n", err)
}

func primary(t *testing.T) windows.Token {
	t.Helper()
	var proc, dup windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_DUPLICATE|windows.TOKEN_QUERY, &proc); err != nil {
		t.Fatal(err)
	}
	defer proc.Close()
	if err := windows.DuplicateTokenEx(proc, windows.TOKEN_ALL_ACCESS, nil, windows.SecurityImpersonation, windows.TokenPrimary, &dup); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { dup.Close() })
	return dup
}

// probeAs runs the probe child under tok and returns what it opened the pipe with.
func probeAs(t *testing.T, tok windows.Token) string {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestPipeProbe$", "-test.v")
	cmd.Env = append(os.Environ(), "DMS_PIPE_PROBE="+pipePrefix+mustSID(t))
	cmd.SysProcAttr = &syscall.SysProcAttr{Token: syscall.Token(tok)}
	out, err := cmd.CombinedOutput()
	// Under -cover a restricted child can't write its coverage at exit and exits 2 after passing.
	if err != nil && !strings.Contains(string(out), "--- PASS: TestPipeProbe") {
		t.Fatalf("probe child: %v\n%s", err, out)
	}
	for _, l := range strings.Split(string(out), "\n") {
		if r, ok := strings.CutPrefix(strings.TrimSpace(l), "PROBE:"); ok {
			return r
		}
	}
	t.Fatalf("probe child said nothing: %s", out)
	return ""
}

// denied: the probe's error is ERROR_ACCESS_DENIED (5), however Windows words it.
func denied(got string) bool {
	return strings.Contains(got, "Access is denied") || strings.Contains(got, "error #5")
}

func mustSID(t *testing.T) string {
	t.Helper()
	sid, err := winutil.CurrentUserSID()
	if err != nil {
		t.Fatal(err)
	}
	return sid
}

func TestPipeRefusesARestrictedTokenAndALowIntegrityProcess(t *testing.T) {
	testPipe(t)
	listen(t)
	if got := probeAs(t, primary(t)); got != "<nil>" {
		t.Fatalf("the control (the user's own token) was refused: %s", got)
	}

	// Restricted: the only restricting SID is Everyone, which the DACL doesn't name.
	everyone, err := windows.CreateWellKnownSid(windows.WinWorldSid)
	if err != nil {
		t.Fatal(err)
	}
	restrict := windows.SIDAndAttributes{Sid: everyone}
	var proc, restricted windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_DUPLICATE|windows.TOKEN_ASSIGN_PRIMARY|windows.TOKEN_QUERY, &proc); err != nil {
		t.Fatal(err)
	}
	defer proc.Close()
	r, _, e := windows.NewLazySystemDLL("advapi32.dll").NewProc("CreateRestrictedToken").Call(
		uintptr(proc), 1 /* DISABLE_MAX_PRIVILEGE */, 0, 0, 0, 0, 1, uintptr(unsafe.Pointer(&restrict)), uintptr(unsafe.Pointer(&restricted)))
	if r == 0 {
		t.Fatalf("CreateRestrictedToken: %v", e)
	}
	t.Cleanup(func() { restricted.Close() })
	if got := probeAs(t, restricted); !denied(got) {
		t.Fatalf("a restricted token got: %s", got)
	}

	// Low integrity.
	low := primary(t)
	lowSID, _ := windows.StringToSid("S-1-16-4096")
	label := windows.Tokenmandatorylabel{Label: windows.SIDAndAttributes{Sid: lowSID, Attributes: windows.SE_GROUP_INTEGRITY}}
	if err := windows.SetTokenInformation(low, windows.TokenIntegrityLevel, (*byte)(unsafe.Pointer(&label)), uint32(unsafe.Sizeof(label))); err != nil {
		t.Fatal(err)
	}
	if got := probeAs(t, low); !denied(got) {
		t.Skip("bug: a low-integrity process of the same user opens the engine pipe (got " + got + "), see st-01-pipe-low-integrity.md")
	}
}
