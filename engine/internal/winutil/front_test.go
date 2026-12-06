package winutil

import (
	"runtime"
	"testing"
)

// frontOwner makes a window to own a dialog and destroys it again; with no
// window of ours in front, it never hands back the window it was given.
func TestFrontOwnerMakesAndDestroysAWindow(t *testing.T) {
	t.Parallel()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	h, done := frontOwner(0)
	if h == 0 {
		t.Fatal("no owner window")
	}
	if v, _, _ := pIsWindowVisible.Call(uintptr(h)); v == 0 {
		t.Fatal("the owner window isn't shown")
	}
	done()
	if v, _, _ := pIsWindowVisible.Call(uintptr(h)); v != 0 {
		t.Fatal("the owner window is still there")
	}
}

func TestFirstBrowserWindowUsesZOrderAndSkipsOtherWindows(t *testing.T) {
	list := []topWindow{
		{handle: 1, pid: 9, visible: true},
		{handle: 2, pid: 8},
		{handle: 3, pid: 8, visible: true, tool: true},
		{handle: 4, pid: 8, visible: true},
		{handle: 5, pid: 8, visible: true},
	}
	if got := firstBrowserWindow(list, 8); got != 4 {
		t.Fatalf("selected window %d, want 4", got)
	}
	if got := firstBrowserWindow(list, 7); got != 0 {
		t.Fatalf("selected window %d for a different process", got)
	}
}

func TestFrontBrowserWindowReportsNoMatch(t *testing.T) {
	if err := FrontBrowserWindow(0); err == nil {
		t.Fatal("focused a window without a browser PID")
	}
}
