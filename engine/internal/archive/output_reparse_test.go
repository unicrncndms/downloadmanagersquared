package archive

import (
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

// A third-party GUID-tagged reparse point stores metadata on the file itself.
func TestOutputAcceptsNonSurrogateReparsePoint(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "stored")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var tag [24]byte // REPARSE_GUID_DATA_BUFFER with no payload
	binary.LittleEndian.PutUint32(tag[:], 0x42)
	copy(tag[8:], "DMS2 archive test")
	var n uint32
	err = windows.DeviceIoControl(windows.Handle(f.Fd()), windows.FSCTL_SET_REPARSE_POINT, &tag[0], uint32(len(tag)), nil, 0, &n, nil)
	if errors.Is(err, windows.ERROR_PRIVILEGE_NOT_HELD) || errors.Is(err, windows.ERROR_NOT_SUPPORTED) || errors.Is(err, windows.ERROR_INVALID_FUNCTION) {
		t.Skipf("cannot create a reparse point on this volume: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	info, err := outputInfo(root, "stored")
	if err != nil {
		t.Fatal(err)
	}
	if !outputIsFile(info) {
		t.Fatalf("reparse file mode %v", info.Mode())
	}
	if err := checkOutputFile(f, info); err != nil {
		t.Fatal(err)
	}
}
