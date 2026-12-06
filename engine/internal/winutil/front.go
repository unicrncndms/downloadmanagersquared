package winutil

import (
	"errors"
	"runtime"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Bringing a dialog to the front from the engine, which runs in the
// background: Windows keeps a background process's new windows behind the
// one in front (Firefox, when the folder picker is asked for from the
// toolbar popup). The dialog is given an owner window that stays on top and
// takes the foreground, with this thread briefly sharing the foreground
// window's input, which Windows allows.

var (
	pCreateWindowExW          = user32.NewProc("CreateWindowExW")
	pDestroyWindow            = user32.NewProc("DestroyWindow")
	pShowWindow               = user32.NewProc("ShowWindow")
	pShowWindowAsync          = user32.NewProc("ShowWindowAsync")
	pIsIconic                 = user32.NewProc("IsIconic")
	pPeekMessage              = user32.NewProc("PeekMessageW")
	pGetWindowLong            = user32.NewProc("GetWindowLongW")
	pGetForegroundWindow      = user32.NewProc("GetForegroundWindow")
	pGetWindowThreadProcessId = user32.NewProc("GetWindowThreadProcessId")
	pAttachThreadInput        = user32.NewProc("AttachThreadInput")
	pSetForegroundWindow      = user32.NewProc("SetForegroundWindow")
	pBringWindowToTop         = user32.NewProc("BringWindowToTop")
	pGetCursorPos             = user32.NewProc("GetCursorPos")
	pGetWindowRect            = user32.NewProc("GetWindowRect")
	pIsWindowVisible          = user32.NewProc("IsWindowVisible")
	pGetCurrentThreadId       = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetCurrentThreadId")
)

const (
	wsPopup         = 0x80000000
	wsExTopmost     = 0x00000008
	wsExToolWindow  = 0x00000080
	swShowNoActive  = 4
	frontOwnerClass = "STATIC" // a predefined class: nothing to register
)

// frontOwner makes a tiny, always-on-top window that has the foreground, to
// own a dialog shown from the background, placed over near when near is a
// visible window, else at the mouse pointer (where the click that asked for
// it was). The dialog centres itself on it. It must be called on the thread
// that shows the dialog; the returned func destroys it.
func frontOwner(near windows.Handle) (windows.Handle, func()) {
	if near != 0 && foregroundIsOurs() {
		return near, func() {} // already in front: near owns it, and is disabled while it shows
	}
	x, y := pointerOr(near)
	cls, _ := windows.UTF16PtrFromString(frontOwnerClass)
	h, _, _ := pCreateWindowExW.Call(wsExTopmost|wsExToolWindow, uintptr(unsafe.Pointer(cls)), 0, wsPopup,
		uintptr(x), uintptr(y), 0, 0, uintptr(near), 0, 0, 0)
	if h == 0 {
		return near, func() {}
	}
	pShowWindow.Call(h, swShowNoActive)
	takeForeground(h)
	return windows.Handle(h), func() { pDestroyWindow.Call(h) }
}

// takeForeground brings h to the front, sharing the foreground window's input
// for the moment it takes.
func takeForeground(h uintptr) bool {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	// AttachThreadInput requires a message queue, including on an RPC thread.
	var msg struct {
		window         uintptr
		id             uint32
		wParam, lParam uintptr
		time           uint32
		x, y           int32
		private        uint32
	}
	pPeekMessage.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0, 0)
	fg, _, _ := pGetForegroundWindow.Call()
	cur, _, _ := pGetCurrentThreadId.Call()
	var other uintptr
	if fg != 0 {
		other, _, _ = pGetWindowThreadProcessId.Call(fg, 0)
	}
	if other != 0 && other != cur {
		if r, _, _ := pAttachThreadInput.Call(cur, other, 1); r != 0 {
			defer pAttachThreadInput.Call(cur, other, 0)
		}
	}
	pBringWindowToTop.Call(h)
	ok, _, _ := pSetForegroundWindow.Call(h)
	return ok != 0 || IsForeground(h)
}

// foregroundIsOurs: the window in front belongs to this process.
func foregroundIsOurs() bool {
	fg, _, _ := pGetForegroundWindow.Call()
	if fg == 0 {
		return false
	}
	var pid uint32
	pGetWindowThreadProcessId.Call(fg, uintptr(unsafe.Pointer(&pid)))
	return pid == windows.GetCurrentProcessId()
}

// pointerOr is the centre of near when it is a visible window, else where the
// mouse pointer is.
func pointerOr(near windows.Handle) (int32, int32) {
	if near != 0 {
		if v, _, _ := pIsWindowVisible.Call(uintptr(near)); v != 0 {
			var r struct{ Left, Top, Right, Bottom int32 }
			if ok, _, _ := pGetWindowRect.Call(uintptr(near), uintptr(unsafe.Pointer(&r))); ok != 0 {
				return (r.Left + r.Right) / 2, (r.Top + r.Bottom) / 2
			}
		}
	}
	var p struct{ X, Y int32 }
	pGetCursorPos.Call(uintptr(unsafe.Pointer(&p)))
	return p.X, p.Y
}

// IsForeground: h is the window in front.
func IsForeground(h uintptr) bool {
	fg, _, _ := pGetForegroundWindow.Call()
	return fg != 0 && fg == h
}

type topWindow struct {
	handle        uintptr
	pid           uint32
	visible, tool bool
}

func firstBrowserWindow(list []topWindow, pid uint32) uintptr {
	for _, w := range list {
		if pid != 0 && w.pid == pid && w.visible && !w.tool {
			return w.handle
		}
	}
	return 0
}

var enumTopWindow = windows.NewCallback(func(h uintptr, list *[]topWindow) uintptr {
	var pid uint32
	pGetWindowThreadProcessId.Call(h, uintptr(unsafe.Pointer(&pid)))
	visible, _, _ := pIsWindowVisible.Call(h)
	style, _, _ := pGetWindowLong.Call(h, ^uintptr(19)) // GWL_EXSTYLE (-20)
	*list = append(*list, topWindow{h, pid, visible != 0, style&wsExToolWindow != 0})
	return 1
})

// FrontBrowserWindow raises the first visible non-tool top-level window of
// pid in EnumWindows z-order. The caller must keep the process open.
func FrontBrowserWindow(pid uint32) error {
	var list []topWindow
	windows.EnumWindows(enumTopWindow, unsafe.Pointer(&list))
	h := firstBrowserWindow(list, pid)
	if h == 0 || !windowOwnedBy(h, pid) {
		return errors.New("no browser window found")
	}
	if iconic, _, _ := pIsIconic.Call(h); iconic != 0 {
		pShowWindowAsync.Call(h, windows.SW_RESTORE)
		// Let the browser process the restore before taking the foreground.
		for until := time.Now().Add(250 * time.Millisecond); iconic != 0; {
			if time.Now().After(until) {
				return errors.New("browser window did not restore")
			}
			time.Sleep(10 * time.Millisecond)
			iconic, _, _ = pIsIconic.Call(h)
		}
	}
	if !windowOwnedBy(h, pid) {
		return errors.New("no browser window found")
	}
	if !takeForeground(h) {
		return errors.New("could not focus the browser window")
	}
	return nil
}

func windowOwnedBy(h uintptr, pid uint32) bool {
	var owner uint32
	pGetWindowThreadProcessId.Call(h, uintptr(unsafe.Pointer(&owner)))
	return owner == pid
}
