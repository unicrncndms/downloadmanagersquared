package archive

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

var errOutputLink = errors.New("the extraction output contains a link or other reparse point")

// Root can report paths relative to its handle. Include the output location
// so the download can recognize files disappearing as the folder is removed.
func outputError(root *os.Root, err error) error {
	switch e := err.(type) {
	case *os.PathError:
		if filepath.IsLocal(e.Path) {
			return &os.PathError{Op: e.Op, Path: filepath.Join(root.Name(), e.Path), Err: e.Err}
		}
	case *os.LinkError:
		return &os.LinkError{Op: e.Op, Old: filepath.Join(root.Name(), e.Old), New: filepath.Join(root.Name(), e.New), Err: e.Err}
	}
	return err
}

// tempPath keeps the usual name if it fits a Windows path component. The
// hash keeps long names distinct and gives restart cleanup the same path.
func tempPath(path string) string {
	const maxComponent = 255 // UTF-16 code units on NTFS
	dir, base := filepath.Split(path)
	if len(base)+len(PartSuffix) <= maxComponent || len(utf16.Encode([]rune(base)))+len(PartSuffix) <= maxComponent {
		return path + PartSuffix
	}
	digest := sha256.Sum256([]byte(strings.ToLower(base)))
	return dir + hex.EncodeToString(digest[:]) + PartSuffix
}

func outputInfo(root *os.Root, path string) (os.FileInfo, error) {
	info, err := root.Lstat(path)
	if err != nil {
		return nil, outputError(root, err)
	}
	if attr, ok := info.Sys().(*syscall.Win32FileAttributeData); ok && attr.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		f, err := root.OpenFile(path, os.O_RDONLY|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
		if err != nil {
			return nil, outputError(root, err)
		}
		defer f.Close()
		if err := checkReparseTag(f); err != nil {
			return nil, err
		}
		return f.Stat()
	}
	return info, nil
}

// A cloud placeholder or a deduplicated file can have a reparse tag without
// redirecting name resolution. Windows reserves bit 29 for name surrogates.
func checkReparseTag(f *os.File) error {
	var info struct {
		attributes uint32
		tag        uint32
	}
	err := windows.GetFileInformationByHandleEx(windows.Handle(f.Fd()), windows.FileAttributeTagInfo,
		(*byte)(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)))
	runtime.KeepAlive(f)
	if err != nil {
		return &os.PathError{Op: "extract", Path: f.Name(), Err: err}
	}
	if info.attributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 && info.tag&0x20000000 != 0 {
		return &os.PathError{Op: "extract", Path: f.Name(), Err: errOutputLink}
	}
	return nil
}

// Go marks some file-backed reparse points irregular. outputInfo has already
// checked their tag. Keep refusing directories, sockets and other file types.
func outputIsFile(info os.FileInfo) bool {
	if info.Mode().IsRegular() {
		return true
	}
	attr, ok := info.Sys().(*syscall.Win32FileAttributeData)
	return ok && info.Mode().Type() == os.ModeIrregular &&
		attr.FileAttributes&(windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_DIRECTORY) == windows.FILE_ATTRIBUTE_REPARSE_POINT
}

// An Extract call and background output operations share the rooted handle.
// Release it between calls so Explorer can move an idle or paused folder.
func (x *Extractor) holdOutput() error {
	x.outMu.Lock()
	defer x.outMu.Unlock()
	if x.outRefs == 0 {
		out, err := x.openOutput()
		if err != nil {
			return err
		}
		x.out = out
	}
	x.outRefs++
	return nil
}

func (x *Extractor) releaseOutput() {
	x.outMu.Lock()
	defer x.outMu.Unlock()
	x.outRefs--
	if x.outRefs == 0 {
		x.out.Close()
		x.out = nil
	}
}

func (x *Extractor) openOutput() (*os.Root, error) {
	dir := x.dir
	parent, name := filepath.Dir(dir), filepath.Base(dir)
	if x.outID == nil {
		if err := os.MkdirAll(parent, 0o755); err != nil {
			return nil, err
		}
	}
	root, err := os.OpenRoot(parent)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if x.outID == nil {
		if err := root.Mkdir(name, 0o755); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
	}
	info, err := outputInfo(root, name)
	if err != nil {
		return nil, err
	}
	out, err := root.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	opened, err := out.Stat(".")
	if err != nil {
		out.Close()
		return nil, err
	}
	if !os.SameFile(info, opened) {
		out.Close()
		return nil, &os.PathError{Op: "extract", Path: dir, Err: errOutputLink}
	}
	if x.outID == nil {
		x.outID = opened
	} else if !os.SameFile(x.outID, opened) {
		out.Close()
		return nil, &os.PathError{Op: "extract", Path: dir, Err: os.ErrNotExist}
	}
	return out, nil
}

// checkOutput rejects existing name surrogates along a relative output path.
// The rooted operations also confine access if a path changes after the check.
func (x *Extractor) checkOutput(path string) error {
	for p := filepath.ToSlash(path); p != "" && p != "."; p = parent(p) {
		if _, err := outputInfo(x.out, p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func (x *Extractor) mkdir(path string) error {
	if err := x.holdOutput(); err != nil {
		return err
	}
	defer x.releaseOutput()
	if err := x.checkOutput(path); err != nil {
		return err
	}
	err := outputError(x.out, x.out.MkdirAll(path, 0o755))
	if err == nil {
		x.noteWrote(path)
	}
	return err
}

func (x *Extractor) noteWrote(path string) {
	x.wroteMu.Lock()
	x.wrote = append(x.wrote, filepath.ToSlash(path))
	x.wroteMu.Unlock()
}

func (x *Extractor) takeWrote() []string {
	x.wroteMu.Lock()
	defer x.wroteMu.Unlock()
	w := x.wrote
	x.wrote = nil
	return w
}

func (x *Extractor) setFolderTime(path string, t time.Time) {
	if err := x.holdOutput(); err != nil {
		return
	}
	defer x.releaseOutput()
	if x.checkOutput(path) == nil {
		x.out.Chtimes(path, t, t)
	}
}

func (x *Extractor) removeTemp(path string) error {
	info, err := outputInfo(x.out, path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !outputIsFile(info) {
		return &os.PathError{Op: "extract", Path: filepath.Join(x.dir, path), Err: os.ErrExist}
	}
	f, err := x.out.OpenFile(path, os.O_RDONLY|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return outputError(x.out, err)
	}
	err = checkOutputFile(f, info)
	f.Close()
	if err != nil {
		return err
	}
	return outputError(x.out, x.out.Remove(path))
}

func (x *Extractor) create(path string) (*os.File, error) {
	if err := x.holdOutput(); err != nil {
		return nil, err
	}
	defer x.releaseOutput()
	if err := x.checkOutput(path); err != nil {
		return nil, err
	}
	if err := x.out.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, outputError(x.out, err)
	}
	tmp := tempPath(path)
	if err := x.removeTemp(tmp); err != nil {
		return nil, err
	}
	out, err := x.out.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o666)
	return out, outputError(x.out, err)
}

func (x *Extractor) discard(path string, out *os.File) {
	out.Close()
	x.removeOutputs([]string{tempPath(path)})
}

// Best-effort cleanup, including when a parked decoder is dropped.
func (x *Extractor) removeOutputs(paths []string) {
	if err := x.holdOutput(); err != nil {
		return
	}
	defer x.releaseOutput()
	for _, path := range paths {
		x.out.Remove(path)
	}
}

// finish marks and timestamps the opened temporary file and publishes it
// through the extraction root. A failed publish removes the temporary file.
func (x *Extractor) finish(e Entry, out *os.File, path string) (err error) {
	if err := x.holdOutput(); err != nil {
		out.Close()
		return err
	}
	defer x.releaseOutput()
	tmp := tempPath(path)
	defer func() {
		if err != nil {
			x.out.Remove(tmp)
		}
	}()
	if x.Mark != nil {
		x.Mark(out)
	}
	attrs := uint32(windows.FILE_ATTRIBUTE_NORMAL)
	if e.ReadOnly {
		attrs = windows.FILE_ATTRIBUTE_READONLY
	}
	var stamp windows.Filetime
	if !e.Modified.IsZero() {
		stamp = windows.NsecToFiletime(e.Modified.UnixNano())
	}
	err = winio.SetFileBasicInfo(out, &winio.FileBasicInfo{
		LastAccessTime: stamp, LastWriteTime: stamp, FileAttributes: attrs,
	})
	info, statErr := out.Stat()
	if err = errors.Join(err, statErr, out.Close()); err != nil {
		return err
	}
	if err := x.checkOutput(path); err != nil {
		return err
	}
	got, err := outputInfo(x.out, tmp)
	if err != nil {
		return err
	}
	if !os.SameFile(info, got) {
		return &os.PathError{Op: "extract", Path: out.Name(), Err: errOutputLink}
	}
	// A file left from an attempt whose end wasn't saved may be read-only.
	if fi, err := outputInfo(x.out, path); err == nil && outputIsFile(fi) && fi.Mode().Perm()&0o200 == 0 {
		if err := x.makeWritable(path, fi); err != nil {
			return err
		}
	}
	if err := outputError(x.out, x.out.Rename(tmp, path)); err != nil {
		return err
	}
	x.noteWrote(path)
	return nil
}

func (x *Extractor) makeWritable(path string, info os.FileInfo) error {
	dir, err := x.out.Open(filepath.Dir(path))
	if err != nil {
		return outputError(x.out, err)
	}
	defer dir.Close()
	// A read-only file can be opened for attribute updates. Open the leaf
	// without following reparse points and make the update on that handle.
	name, err := windows.NewNTUnicodeString(filepath.Base(path))
	if err != nil {
		return err
	}
	oa := windows.OBJECT_ATTRIBUTES{RootDirectory: windows.Handle(dir.Fd()), ObjectName: name, Attributes: windows.OBJ_CASE_INSENSITIVE}
	oa.Length = uint32(unsafe.Sizeof(oa))
	var handle windows.Handle
	err = windows.NtCreateFile(&handle, windows.FILE_READ_ATTRIBUTES|windows.FILE_WRITE_ATTRIBUTES|windows.SYNCHRONIZE,
		&oa, &windows.IO_STATUS_BLOCK{}, nil, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		windows.FILE_OPEN, windows.FILE_OPEN_REPARSE_POINT|windows.FILE_NON_DIRECTORY_FILE|windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0)
	runtime.KeepAlive(dir)
	if err != nil {
		return &os.PathError{Op: "extract", Path: filepath.Join(x.dir, path), Err: err}
	}
	f := os.NewFile(uintptr(handle), filepath.Join(x.dir, path))
	defer f.Close()
	if err := checkOutputFile(f, info); err != nil {
		return err
	}
	attrs, err := winio.GetFileBasicInfo(f)
	if err != nil {
		return err
	}
	attrs.FileAttributes &^= windows.FILE_ATTRIBUTE_READONLY
	if attrs.FileAttributes == 0 {
		attrs.FileAttributes = windows.FILE_ATTRIBUTE_NORMAL
	}
	return winio.SetFileBasicInfo(f, attrs)
}

func checkOutputFile(f *os.File, info os.FileInfo) error {
	var attrs windows.ByHandleFileInformation
	err := windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &attrs)
	runtime.KeepAlive(f)
	if err != nil {
		return err
	}
	got, err := f.Stat()
	if err != nil {
		return err
	}
	if attrs.NumberOfLinks != 1 || !os.SameFile(info, got) {
		return &os.PathError{Op: "extract", Path: f.Name(), Err: errOutputLink}
	}
	if attrs.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return checkReparseTag(f)
	}
	return nil
}
