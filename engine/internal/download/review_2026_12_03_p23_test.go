package download

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pkg/sftp"
)

// rwStallFS serves data over SFTP; its stallAt-th Stat (the probe is the
// first) never answers until release is closed.
type rwStallFS struct {
	data    []byte
	stats   atomic.Int32
	stallAt int32
	release chan struct{}
}

type rwInfo struct{ n int64 }

func (i rwInfo) Name() string     { return "big.bin" }
func (i rwInfo) Size() int64      { return i.n }
func (rwInfo) Mode() os.FileMode  { return 0o644 }
func (rwInfo) ModTime() time.Time { return time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC) }
func (rwInfo) IsDir() bool        { return false }
func (rwInfo) Sys() any           { return nil }

func (s *rwStallFS) Fileread(*sftp.Request) (io.ReaderAt, error)  { return bytes.NewReader(s.data), nil }
func (s *rwStallFS) Filewrite(*sftp.Request) (io.WriterAt, error) { return nil, os.ErrPermission }
func (s *rwStallFS) Filecmd(*sftp.Request) error                  { return os.ErrPermission }
func (s *rwStallFS) Filelist(*sftp.Request) (sftp.ListerAt, error) {
	if s.stats.Add(1) == s.stallAt {
		<-s.release
	}
	return oneInfo{rwInfo{int64(len(s.data))}}, nil
}

// Review 18: the server answers the probe and opens the worker's session, then
// never answers the worker's first file stat. The chunk's stall timer must
// end that wait so the chunk is retried and the download finishes.
func TestReview18SFTPStallBeforeStream(t *testing.T) {
	old := stallTimeout
	stallTimeout = 500 * time.Millisecond
	defer func() { stallTimeout = old }()
	useSFTPStore(t)
	data := randomData(256 << 10)
	fs := &rwStallFS{data: data, stallAt: 2, release: make(chan struct{})}
	t.Cleanup(func() { close(fs.release) })
	f := newFakeSSH(t, nil)
	f.password = "pw"
	f.handlers = &sftp.Handlers{FileGet: fs, FilePut: fs, FileCmd: fs, FileList: fs}
	f.start()
	f.trust(t)
	clean, user, host, login, _ := SplitSFTP("sftp://bob:pw@"+f.hostPort()+"/big.bin", "", "")
	SFTP.SaveLogin(host, user, login)
	dir := t.TempDir()
	env := &testEnv{ifaces: []Iface{newDialLog().iface("eth", 1)}, main: "eth", finished: make(chan struct{})}
	d := New(env, State{ID: "rw18", URL: clean, Dir: dir, Size: -1})
	d.Start()
	defer d.Stop(StatusPaused)
	st := settle(d, 10*time.Second)
	if st.Status != StatusCompleted {
		t.Fatalf("status %s after 10 s (%d stats seen): %s", st.Status, fs.stats.Load(), st.Error)
	}
	checkFile(t, filepath.Join(dir, "big.bin"), data)
}
