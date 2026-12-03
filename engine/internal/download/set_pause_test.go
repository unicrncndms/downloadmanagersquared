package download

import (
	"context"
	"testing"
	"time"
)

// Ticket 78: a step pauses a part whose run waits to Hold the Set (a pending
// move). The pause waits for that run and the run for the step: the Set
// must do the pause after the step, not inside it.
func TestASetStepPausingAPartThatWaitsToHoldDoesNotDeadlock(t *testing.T) {
	t.Parallel()
	env := &setEnv{testEnv: testEnv{ifaces: []Iface{iface("eth", 1, 0)}, main: "eth"}}
	into, to := t.TempDir(), t.TempDir()
	d := New(env, State{ID: "p1", URL: "http://127.0.0.1:1/x", Dir: into, Size: -1, Status: StatusQueued,
		Folder: &Folder{On: true, Into: into, Moving: to}})
	s := NewSet("k", "big.7z")
	s.SetMembers(map[int]*Download{1: d})
	paused := make(chan struct{})
	var once bool
	s.stepFn = func(ctx context.Context, run *setRun) (bool, error) {
		if once {
			return false, nil
		}
		once = true
		d.Start()
		for s.holds.Load() == 0 { // the part's run waits for stepMu in Hold
			time.Sleep(time.Millisecond)
		}
		s.pauseAfterStep(func() { d.pauseWith("Paused: test"); close(paused) })
		return false, nil
	}
	s.Start()
	defer s.Stop()
	select {
	case <-paused:
	case <-time.After(10 * time.Second):
		t.Fatal("deadlock: the step waits for a run that waits for the step")
	}
}
