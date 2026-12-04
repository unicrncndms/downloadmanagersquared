package winutil

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Just enough COM for a shortcut and the folder and file pickers: objects are called
// through their vtables by method index, as the Windows headers declare them.

var (
	ole32                        = windows.NewLazySystemDLL("ole32.dll")
	pCoCreateInstance            = ole32.NewProc("CoCreateInstance")
	pSHCreateItemFromParsingName = shell32.NewProc("SHCreateItemFromParsingName")

	clsidShellLink      = windows.GUID{Data1: 0x00021401, Data4: [8]byte{0xc0, 0, 0, 0, 0, 0, 0, 0x46}}
	iidShellLinkW       = windows.GUID{Data1: 0x000214f9, Data4: [8]byte{0xc0, 0, 0, 0, 0, 0, 0, 0x46}}
	iidPersistFile      = windows.GUID{Data1: 0x0000010b, Data4: [8]byte{0xc0, 0, 0, 0, 0, 0, 0, 0x46}}
	clsidFileOpenDialog = windows.GUID{Data1: 0xdc1c5a9c, Data2: 0xe88a, Data3: 0x4dde, Data4: [8]byte{0xa5, 0xa1, 0x60, 0xf8, 0x2a, 0x20, 0xae, 0xf7}}
	iidFileOpenDialog   = windows.GUID{Data1: 0xd57c7288, Data2: 0xd4ad, Data3: 0x4768, Data4: [8]byte{0xbe, 0x02, 0x9d, 0x96, 0x95, 0x32, 0xd9, 0x60}}
	iidShellItem        = windows.GUID{Data1: 0x43826d1e, Data2: 0xe718, Data3: 0x42ee, Data4: [8]byte{0xbc, 0x55, 0xa1, 0xe2, 0x61, 0xc3, 0x7b, 0xfe}}
)

// Vtable indices (IUnknown's three methods come first in each).
const (
	mRelease = 2

	mShellLinkSetDescription      = 7
	mShellLinkSetWorkingDirectory = 9
	mShellLinkSetIconLocation     = 17
	mShellLinkSetPath             = 20
	mPersistFileSave              = 6

	mDialogShow           = 3
	mDialogSetFileTypes   = 4
	mDialogSetOptions     = 9
	mDialogGetOptions     = 10
	mDialogSetFolder      = 12
	mDialogSetTitle       = 17
	mItemDisplayName      = 5
	mOpenDialogGetResults = 27 // IFileOpenDialog, after IFileDialog's methods
	mItemArrayGetCount    = 7
	mItemArrayGetItemAt   = 8

	fosPickFolders      = 0x20
	fosAllowMultiSelect = 0x200
	fosForceFileSystem  = 0x40
	sigdnFileSysPath    = 0x80058000
)

type comObject struct{ vtbl *[32]uintptr }

func (o *comObject) call(method int, args ...uintptr) error {
	r, _, _ := syscall.SyscallN(o.vtbl[method], append([]uintptr{uintptr(unsafe.Pointer(o))}, args...)...)
	return hresult(r)
}

func (o *comObject) release() { o.call(mRelease) }

func hresult(r uintptr) error {
	if int32(r) < 0 {
		return windows.Errno(r)
	}
	return nil
}

// withCOM runs f on one OS thread with COM initialized there (single-threaded,
// as shell objects want).
func withCOM(f func() error) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED|windows.COINIT_DISABLE_OLE1DDE)
	if err == nil || errors.Is(err, windows.Errno(1)) { // S_FALSE: already initialized
		defer windows.CoUninitialize()
	}
	return f()
}

func createInstance(clsid, iid *windows.GUID) (*comObject, error) {
	var o *comObject
	r, _, _ := pCoCreateInstance.Call(uintptr(unsafe.Pointer(clsid)), 0, 1 /* CLSCTX_INPROC_SERVER */, uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&o)))
	if err := hresult(r); err != nil {
		return nil, err
	}
	return o, nil
}

func wstr(s string) *uint16 {
	p, _ := windows.UTF16PtrFromString(s)
	return p
}

var pSHChangeNotify = shell32.NewProc("SHChangeNotify")

// IconsChanged tells Explorer that icons may have changed. Explorer and the
// taskbar cache an exe's icon by path, so an upgrade that replaces the exe
// in place keeps showing the old icon until told (or until a reboot). paths
// are the files whose icon changed (the exe, its .ico, its shortcuts); the
// shortcuts the user pinned to the taskbar are told too, as each keeps its
// own cached icon.
func IconsChanged(paths ...string) {
	const shcneUpdateItem, shcnfPathW = 0x2000, 5
	pinned, _ := filepath.Glob(filepath.Join(os.Getenv("APPDATA"), `Microsoft\Internet Explorer\Quick Launch\User Pinned\TaskBar\*.lnk`))
	for _, p := range append(paths, pinned...) {
		w := wstr(p)
		pSHChangeNotify.Call(shcneUpdateItem, shcnfPathW, uintptr(unsafe.Pointer(w)), 0)
		runtime.KeepAlive(w)
	}
	AssociationsChanged()
}

// AssociationsChanged tells Explorer to refresh its file and protocol handlers.
func AssociationsChanged() {
	const shcneAssocChanged, shcnfIDList = 0x08000000, 0
	pSHChangeNotify.Call(shcneAssocChanged, shcnfIDList, 0, 0)
}

// CreateShortcut writes a .lnk at lnk that starts target, showing icon (an
// .ico file; empty for the target's own).
func CreateShortcut(lnk, target, workDir, desc, icon string) error {
	return withCOM(func() error {
		sl, err := createInstance(&clsidShellLink, &iidShellLinkW)
		if err != nil {
			return err
		}
		defer sl.release()
		strs := []*uint16{wstr(target), wstr(workDir), wstr(desc), wstr(icon), wstr(lnk)}
		defer runtime.KeepAlive(strs)
		for i, m := range []int{mShellLinkSetPath, mShellLinkSetWorkingDirectory, mShellLinkSetDescription} {
			if err := sl.call(m, uintptr(unsafe.Pointer(strs[i]))); err != nil {
				return err
			}
		}
		if icon != "" {
			if err := sl.call(mShellLinkSetIconLocation, uintptr(unsafe.Pointer(strs[3])), 0); err != nil {
				return err
			}
		}
		var pf *comObject
		if err := sl.call(0, uintptr(unsafe.Pointer(&iidPersistFile)), uintptr(unsafe.Pointer(&pf))); err != nil {
			return err
		}
		defer pf.release()
		return pf.call(mPersistFileSave, uintptr(unsafe.Pointer(strs[4])), 1)
	})
}

// PickFolder shows Windows' folder picker over owner, opened at start. False
// if the user cancelled.
func PickFolder(owner windows.Handle, start, title string) (string, bool) {
	paths := pick(owner, start, title, fosPickFolders, nil)
	if len(paths) == 0 {
		return "", false
	}
	return paths[0], true
}

// PickFiles shows Windows' file picker over owner for files matching spec
// (such as "*.torrent;*.meta4"), described as kind. Several can be chosen;
// none if the user cancelled.
func PickFiles(owner windows.Handle, title, kind, spec string) []string {
	return pick(owner, "", title, fosAllowMultiSelect, func(d *comObject) {
		filter := [2]*uint16{wstr(kind), wstr(spec)} // one COMDLG_FILTERSPEC
		d.call(mDialogSetFileTypes, 1, uintptr(unsafe.Pointer(&filter)))
		runtime.KeepAlive(filter)
	})
}

// pick shows the file open dialog with opts added, in front even when the
// engine is in the background (frontOwner), and returns the paths chosen.
func pick(owner windows.Handle, start, title string, opts uint32, setup func(d *comObject)) []string {
	var paths []string
	withCOM(func() error {
		d, err := createInstance(&clsidFileOpenDialog, &iidFileOpenDialog)
		if err != nil {
			return err
		}
		defer d.release()
		var have uint32
		if err := d.call(mDialogGetOptions, uintptr(unsafe.Pointer(&have))); err != nil {
			return err
		}
		if err := d.call(mDialogSetOptions, uintptr(have|opts|fosForceFileSystem)); err != nil {
			return err
		}
		if setup != nil {
			setup(d)
		}
		t, s := wstr(title), wstr(start)
		d.call(mDialogSetTitle, uintptr(unsafe.Pointer(t)))
		if start != "" {
			var item *comObject
			r, _, _ := pSHCreateItemFromParsingName.Call(uintptr(unsafe.Pointer(s)), 0, uintptr(unsafe.Pointer(&iidShellItem)), uintptr(unsafe.Pointer(&item)))
			if hresult(r) == nil {
				d.call(mDialogSetFolder, uintptr(unsafe.Pointer(item)))
				item.release()
			}
		}
		runtime.KeepAlive(t)
		runtime.KeepAlive(s)
		front, done := frontOwner(owner)
		defer done()
		if err := d.call(mDialogShow, uintptr(front)); err != nil {
			return err // cancelled, mostly
		}
		var items *comObject
		if err := d.call(mOpenDialogGetResults, uintptr(unsafe.Pointer(&items))); err != nil {
			return err
		}
		defer items.release()
		var n uint32
		if err := items.call(mItemArrayGetCount, uintptr(unsafe.Pointer(&n))); err != nil {
			return err
		}
		for i := range n {
			var item *comObject
			if items.call(mItemArrayGetItemAt, uintptr(i), uintptr(unsafe.Pointer(&item))) != nil {
				continue
			}
			var p *uint16
			if item.call(mItemDisplayName, sigdnFileSysPath, uintptr(unsafe.Pointer(&p))) == nil {
				paths = append(paths, windows.UTF16PtrToString(p))
				windows.CoTaskMemFree(unsafe.Pointer(p))
			}
			item.release()
		}
		return nil
	})
	return paths
}
