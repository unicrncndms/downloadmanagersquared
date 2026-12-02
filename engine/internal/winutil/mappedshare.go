package winutil

import (
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var wnetGetConnection = windows.NewLazySystemDLL("mpr.dll").NewProc("WNetGetConnectionW")

// MappedShare returns a mapped drive's network name, or "" when the mapping
// cannot be read in the current Windows logon session.
func MappedShare(volume string) string {
	local, err := windows.UTF16PtrFromString(volume)
	if err != nil {
		return ""
	}
	var remote [windows.MAX_PATH]uint16
	size := uint32(len(remote))
	status, _, _ := wnetGetConnection.Call(
		uintptr(unsafe.Pointer(local)), uintptr(unsafe.Pointer(&remote[0])), uintptr(unsafe.Pointer(&size)))
	runtime.KeepAlive(local)
	if status == 0 {
		return windows.UTF16ToString(remote[:])
	}
	// A remembered mapping may be offline. Its registry value supplies
	// the same share name without opening the mapped drive.
	key, err := registry.OpenKey(registry.CURRENT_USER, `Network\`+strings.TrimSuffix(volume, ":"), registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer key.Close()
	path, _, _ := key.GetStringValue("RemotePath")
	return path
}
