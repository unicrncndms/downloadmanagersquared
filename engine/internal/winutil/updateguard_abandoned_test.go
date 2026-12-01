package winutil

import (
	"os"
	"os/exec"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

const abandonedGuard = `Local\downloadmanagersquared-updating-abandoned-test`

// TestGuardHolder is the child of the test below: it takes the guard and dies holding it.
func TestGuardHolder(t *testing.T) {
	t.Parallel()
	if os.Getenv("DMS_GUARD_HOLDER") == "" {
		t.Skip("run by TestWaitUpdateTreatsAnAbandonedGuardAsReleased")
	}
	name, _ := windows.UTF16PtrFromString(abandonedGuard)
	h, err := windows.OpenMutex(windows.SYNCHRONIZE, false, name)
	if err != nil {
		t.Fatal(err)
	}
	if ev, _ := windows.WaitForSingleObject(h, 5000); ev != windows.WAIT_OBJECT_0 {
		t.Fatalf("wait gave %d", ev)
	}
	os.Exit(0) // never released
}

// A holder that dies without releasing leaves the mutex abandoned: WaitUpdate
// takes that as released and returns at once, it does not sit out the wait.
func TestWaitUpdateTreatsAnAbandonedGuardAsReleased(t *testing.T) {
	// The mutex lives while a handle is open; this one keeps it for the child to take and die on.
	name, _ := windows.UTF16PtrFromString(abandonedGuard)
	keep, err := windows.CreateMutex(nil, false, name)
	if keep == 0 {
		t.Fatal(err)
	}
	t.Cleanup(func() { windows.CloseHandle(keep) })

	cmd := exec.Command(os.Args[0], "-test.run=^TestGuardHolder$")
	cmd.Env = append(os.Environ(), "DMS_GUARD_HOLDER=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("holder: %v\n%s", err, out)
	}

	old := updateGuard
	updateGuard = abandonedGuard
	t.Cleanup(func() { updateGuard = old })
	start := time.Now()
	if !WaitUpdate(30 * time.Second) {
		t.Fatal("the guard was not seen")
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("WaitUpdate sat %s on an abandoned guard", d)
	}
}

// A guard held for ever is waited on for the given time and no longer, so the
// host (updateWait, 60 s) gives up and goes on.
func TestWaitUpdateGivesUpOnAGuardHeldForever(t *testing.T) {
	old := updateGuard
	updateGuard = `Local\downloadmanagersquared-updating-forever-test`
	t.Cleanup(func() { updateGuard = old })

	held, release := make(chan struct{}), make(chan struct{})
	go func() {
		r := HoldUpdate()
		close(held)
		<-release
		r()
	}()
	<-held
	t.Cleanup(func() { close(release) })

	start := time.Now()
	if !WaitUpdate(300 * time.Millisecond) {
		t.Fatal("the held guard wasn't reported")
	}
	if d := time.Since(start); d < 250*time.Millisecond || d > 3*time.Second {
		t.Fatalf("waited %s for a 300 ms limit", d)
	}
}
