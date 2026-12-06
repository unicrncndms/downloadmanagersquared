package window

import (
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/jchv/go-webview2/pkg/edge"
	"golang.org/x/sys/windows"

	"downloadmanagersquared/engine/internal/winutil"
)

var (
	user32                 = windows.NewLazySystemDLL("user32.dll")
	kernel32               = windows.NewLazySystemDLL("kernel32.dll")
	pRegisterClassEx       = user32.NewProc("RegisterClassExW")
	pCreateWindowEx        = user32.NewProc("CreateWindowExW")
	pDestroyWindow         = user32.NewProc("DestroyWindow")
	pDefWindowProc         = user32.NewProc("DefWindowProcW")
	pShowWindow            = user32.NewProc("ShowWindow")
	pUpdateWindow          = user32.NewProc("UpdateWindow")
	pIsIconic              = user32.NewProc("IsIconic")
	pSetForegroundWindow   = user32.NewProc("SetForegroundWindow")
	pPostMessage           = user32.NewProc("PostMessageW")
	pSendMessage           = user32.NewProc("SendMessageW")
	pPostThreadMessage     = user32.NewProc("PostThreadMessageW")
	pPostQuitMessage       = user32.NewProc("PostQuitMessage")
	pGetMessage            = user32.NewProc("GetMessageW")
	pTranslateMessage      = user32.NewProc("TranslateMessage")
	pDispatchMessage       = user32.NewProc("DispatchMessageW")
	pGetCursorPos          = user32.NewProc("GetCursorPos")
	pMonitorFromPoint      = user32.NewProc("MonitorFromPoint")
	pGetMonitorInfo        = user32.NewProc("GetMonitorInfoW")
	pLoadCursor            = user32.NewProc("LoadCursorW")
	pSetThreadDpiAwareness = user32.NewProc("SetThreadDpiAwarenessContext")
	pSetClassLongPtr       = user32.NewProc("SetClassLongPtrW")
	pCreateSolidBrush      = windows.NewLazySystemDLL("gdi32.dll").NewProc("CreateSolidBrush")
	pGetDpiForSystem       = user32.NewProc("GetDpiForSystem")
	pGetWindowRect         = user32.NewProc("GetWindowRect")
	pIsZoomed              = user32.NewProc("IsZoomed")
	pEnumDisplayMonitors   = user32.NewProc("EnumDisplayMonitors")
	pGetCurrentThreadID    = kernel32.NewProc("GetCurrentThreadId")
	pOleInitialize         = windows.NewLazySystemDLL("ole32.dll").NewProc("OleInitialize")
)

const (
	className          = "DMSDownloadsWindow"
	wsOverlappedWindow = 0x00CF0000
	swShow             = 5
	swMaximize         = 3
	swRestore          = 9

	wmDestroy       = 0x0002
	wmMove          = 0x0003
	wmSize          = 0x0005
	wmActivate      = 0x0006
	wmClose         = 0x0010
	wmGetMinMaxInfo = 0x0024
	wmSettingChange = 0x001A
	wmSetIcon       = 0x0080
	wmMoving        = 0x0216
	wmApp           = 0x8000

	gclpHbrBackground = ^uintptr(9) // GCLP_HBRBACKGROUND (-10)
)

type point struct{ x, y int32 }

type rect struct{ left, top, right, bottom int32 }

type msg struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      point
}

type wndClassEx struct {
	size       uint32
	style      uint32
	wndProc    uintptr
	clsExtra   int32
	wndExtra   int32
	instance   windows.Handle
	icon       windows.Handle
	cursor     windows.Handle
	background windows.Handle
	menuName   *uint16
	className  *uint16
	iconSm     windows.Handle
}

type minMaxInfo struct {
	reserved, maxSize, maxPosition, minTrackSize, maxTrackSize point
}

type monitorInfo struct {
	size    uint32
	monitor rect
	work    rect
	flags   uint32
}

var (
	classOnce sync.Once
	classErr  error
	minSize   atomic.Pointer[[2]int32] // the smallest the window may be dragged to, in pixels
	// The client area's brushes, made once with the class: light or dark, as matchPage picks.
	lightBgBrush, darkBgBrush uintptr
)

func registerClass() error {
	classOnce.Do(func() {
		lightBgBrush, _, _ = pCreateSolidBrush.Call(colorRef(lightBg))
		darkBgBrush, _, _ = pCreateSolidBrush.Call(colorRef(darkBg))
		var inst windows.Handle
		windows.GetModuleHandleEx(0, nil, &inst)
		name, _ := windows.UTF16PtrFromString(className)
		arrow, _, _ := pLoadCursor.Call(0, 32512) // IDC_ARROW
		wc := wndClassEx{
			wndProc:   windows.NewCallback(wndProc),
			instance:  inst,
			cursor:    windows.Handle(arrow),
			className: name,
		}
		wc.size = uint32(unsafe.Sizeof(wc))
		if r, _, err := pRegisterClassEx.Call(uintptr(unsafe.Pointer(&wc))); r == 0 {
			classErr = err
		}
	})
	return classErr
}

// wndProc takes lParam as a number: most messages pack coordinates or flags in it,
// and a small one typed as a pointer makes the runtime stop the process when it
// copies this stack. Only WM_GETMINMAXINFO's is a pointer.
func wndProc(hwnd, m, wp, lp uintptr) uintptr {
	vv, ok := views.Load(hwnd)
	if !ok {
		r, _, _ := pDefWindowProc.Call(hwnd, m, wp, lp)
		return r
	}
	v := vv.(*view)
	switch m {
	case wmSize:
		v.chromium.Resize()
		v.noteNormal()
	case wmMove, wmMoving:
		v.chromium.NotifyParentWindowPositionChanged()
		v.noteNormal()
	case wmActivate:
		if wp&0xFFFF != 0 { // not WA_INACTIVE: the page gets the keyboard
			v.chromium.Focus()
		}
	case wmSettingChange: // maybe light or dark mode changed; the page follows by itself
		matchTitleBar(hwnd)
		matchPage(hwnd, v.chromium)
	case wmClose:
		v.savePlacement()
		v.closeWebView()
		pDestroyWindow.Call(hwnd)
		return 0
	case wmDestroy:
		pPostQuitMessage.Call(0) // ends this thread's loop, run's
		return 0
	case wmGetMinMaxInfo:
		if s := minSize.Load(); s != nil {
			mm := (*minMaxInfo)(*(*unsafe.Pointer)(unsafe.Pointer(&lp)))
			mm.minTrackSize = point{s[0], s[1]}
		}
		return 0
	}
	r, _, _ := pDefWindowProc.Call(hwnd, m, wp, lp)
	return r
}

// centred places a cx×cy window in the middle of the screen the mouse is on
// (where the tray icon was clicked), within its work area.
func centred(cx, cy int) (x, y, w, h int) {
	var p point
	pGetCursorPos.Call(uintptr(unsafe.Pointer(&p)))
	mon, _, _ := pMonitorFromPoint.Call(uintptr(*(*uint64)(unsafe.Pointer(&p))), 1) // MONITOR_DEFAULTTOPRIMARY
	mi := monitorInfo{}
	mi.size = uint32(unsafe.Sizeof(mi))
	if r, _, _ := pGetMonitorInfo.Call(mon, uintptr(unsafe.Pointer(&mi))); r == 0 {
		return 100, 100, cx, cy
	}
	wa := mi.work
	aw, ah := int(wa.right-wa.left), int(wa.bottom-wa.top)
	w, h = min(cx, aw), min(cy, ah)
	return int(wa.left) + (aw-w)/2, int(wa.top) + (ah-h)/2, w, h
}

// The title bar takes the colours of the pages' header (ui.css --panel and
// --text), light or dark as Windows is set, so it doesn't stay white over a
// dark page.
const (
	lightPanel, lightText = 0xffffff, 0x16181d
	darkPanel, darkText   = 0x1d2026, 0xe8eaee
)

func matchTitleBar(hwnd uintptr) {
	if winutil.AppsDark() {
		winutil.SetTitleBar(hwnd, true, darkPanel, darkText)
	} else {
		winutil.SetTitleBar(hwnd, false, lightPanel, lightText)
	}
}

// The page's background (ui.css --bg, light and dark), so the window's client
// area and WebView2 are that colour before the page's first paint, not white.
const (
	lightBg = 0xf6f7f9
	darkBg  = 0x15171b
)

// matchPage paints the client area with the page's background and, once c is
// embedded (not nil and its controller made), sets WebView2's default background
// to match. Before Embed, pass nil for c.
func matchPage(hwnd uintptr, c *edge.Chromium) {
	bg, brush := uint32(lightBg), lightBgBrush
	if winutil.AppsDark() {
		bg, brush = darkBg, darkBgBrush
	}
	pSetClassLongPtr.Call(hwnd, gclpHbrBackground, brush)
	if c == nil {
		return
	}
	ctl := c.GetController()
	if ctl == nil {
		return
	}
	c2 := ctl.GetICoreWebView2Controller2()
	if c2 == nil {
		return
	}
	c2.PutDefaultBackgroundColor(edge.COREWEBVIEW2_COLOR{A: 255, R: uint8(bg >> 16), G: uint8(bg >> 8), B: uint8(bg)})
	(*comObject)(unsafe.Pointer(c2)).call(comRelease) // QueryInterface added a reference
}

// colorRef turns 0xRRGGBB into a COLORREF (0x00BBGGRR).
func colorRef(c uint32) uintptr { return uintptr(c>>16&0xff | c&0xff00 | (c&0xff)<<16) }

// noteNormal remembers the window's rectangle while it is neither maximised nor
// minimised, so closing from either still saves where it normally sits.
func (v *view) noteNormal() {
	if z, _, _ := pIsZoomed.Call(v.hwnd); z != 0 {
		return
	}
	if i, _, _ := pIsIconic.Call(v.hwnd); i != 0 {
		return
	}
	var r rect
	if ok, _, _ := pGetWindowRect.Call(v.hwnd, uintptr(unsafe.Pointer(&r))); ok != 0 {
		v.normal = r
	}
}

func (v *view) savePlacement() {
	r := v.normal
	z, _, _ := pIsZoomed.Call(v.hwnd)
	savePlacement(v.dir, placement{int(r.left), int(r.top), int(r.right - r.left), int(r.bottom - r.top), z != 0})
}

// workAreas are the monitors' work areas, in screen pixels.
func workAreas() []rect {
	var out []rect
	cb := windows.NewCallback(func(mon, dc, _ uintptr, _ uintptr) uintptr {
		mi := monitorInfo{}
		mi.size = uint32(unsafe.Sizeof(mi))
		if r, _, _ := pGetMonitorInfo.Call(mon, uintptr(unsafe.Pointer(&mi))); r != 0 {
			out = append(out, mi.work)
		}
		return 1
	})
	pEnumDisplayMonitors.Call(0, 0, cb, 0)
	return out
}
