package download

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/base64"
	"io"
	"math"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// Hostile SFTP servers, saved state and key files (security test ticket 06).

// A state file whose HostAsk carries a key is not trusted: the key is kept
// only when the user answers, and then only if it is the one whose
// fingerprint was shown.
func TestSFTPStateHostAskIsNotTrustedWithoutTheUser(t *testing.T) {
	useSFTPStore(t)
	f := newFakeSSH(t, []byte("x"))
	f.password = "pw"
	f.start()
	key := f.hostKey.PublicKey()
	if err := SFTP.SaveLogin(f.hostPort(), "bob", Secret("ppw")); err != nil {
		t.Fatal(err)
	}
	ask := &HostKeyAsk{Host: f.hostPort(), Fingerprint: fingerprint(key), Key: base64.StdEncoding.EncodeToString(key.Marshal())}
	d := New(&testEnv{}, State{ID: "ha", URL: f.url("bob"), Dir: t.TempDir(), Size: -1, HostAsk: ask})
	// Loading the state trusts nothing: the server is still asked about, and no login goes out.
	r, err := SFTP.probe(context.Background(), plainDial, Link{URL: f.url("bob")})
	if err != nil || r.hostKey == nil || f.auths != 0 {
		t.Fatalf("probe %+v, %v, %d logins; want the key asked about and no login", r, err, f.auths)
	}
	if len(SFTP.HostKey(f.hostPort())) != 0 {
		t.Fatal("the key from the state file is trusted")
	}
	// The key in the file is not the one whose fingerprint it shows: the user's yes is refused.
	other, _ := newSigner(t)
	d.st.HostAsk = &HostKeyAsk{Host: f.hostPort(), Fingerprint: fingerprint(key), Key: base64.StdEncoding.EncodeToString(other.PublicKey().Marshal())}
	if err := d.TrustHostKey(); err == nil || len(SFTP.HostKey(f.hostPort())) != 0 {
		t.Errorf("a key that is not the one shown was trusted: %v", err)
	}
}

// A host key of another type is asked about like any other, before a login.
func TestSFTPUnusualHostKeyTypeIsAskedAbout(t *testing.T) {
	useSFTPStore(t)
	f := newFakeSSH(t, []byte("x"))
	f.password = "pw"
	priv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	f.hostKey, _ = ssh.NewSignerFromKey(priv)
	f.start()
	SFTP.SaveLogin(f.hostPort(), "bob", Secret("ppw"))
	r, err := SFTP.probe(context.Background(), plainDial, Link{URL: f.url("bob")})
	if err != nil || r.hostKey == nil || !strings.HasPrefix(r.hostKey.Fingerprint, "SHA256:") || f.auths != 0 {
		t.Fatalf("probe %+v, %v, %d logins", r, err, f.auths)
	}
}

// A server that answers with endless text instead of an SSH banner ends the
// probe with an error, and quickly.
func TestSFTPHugeBannerFails(t *testing.T) {
	useSFTPStore(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				line := strings.Repeat("a", 100) + "\r\n"
				for range 40000 { // 4 MB
					if _, err := c.Write([]byte(line)); err != nil {
						return
					}
				}
			}()
		}
	}()
	SFTP.SaveLogin(ln.Addr().String(), "bob", Secret("ppw"))
	done := make(chan probeResult, 1)
	go func() {
		r, _ := SFTP.probe(context.Background(), plainDial, Link{URL: "sftp://bob@" + ln.Addr().String() + "/x"})
		done <- r
	}()
	select {
	case r := <-done:
		if r.status == 200 || r.size != 0 {
			t.Error("a server with no SSH banner was probed")
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the probe was still reading the banner after 15 s")
	}
}

// bigFS is an SFTP server whose one file claims 2^63-1 bytes.
type bigFS struct{}

type bigInfo struct{}

func (bigInfo) Name() string       { return "big.bin" }
func (bigInfo) Size() int64        { return math.MaxInt64 }
func (bigInfo) Mode() os.FileMode  { return 0o644 }
func (bigInfo) ModTime() time.Time { return time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC) }
func (bigInfo) IsDir() bool        { return false }
func (bigInfo) Sys() any           { return nil }

type oneInfo []os.FileInfo

func (l oneInfo) ListAt(f []os.FileInfo, off int64) (int, error) {
	if off >= int64(len(l)) {
		return 0, io.EOF
	}
	n := copy(f, l[off:])
	if n < len(f) {
		return n, io.EOF
	}
	return n, nil
}

func (bigFS) Fileread(*sftp.Request) (io.ReaderAt, error)  { return nil, os.ErrPermission }
func (bigFS) Filewrite(*sftp.Request) (io.WriterAt, error) { return nil, os.ErrPermission }
func (bigFS) Filecmd(*sftp.Request) error                  { return os.ErrPermission }
func (bigFS) Filelist(*sftp.Request) (sftp.ListerAt, error) {
	return oneInfo{bigInfo{}}, nil
}

// File attributes that claim 2^63-1 bytes are refused for lack of space before
// any file is made.
func TestSFTPHugeSizeIsRefused(t *testing.T) {
	useSFTPStore(t)
	f := newFakeSSH(t, nil)
	f.password = "pw"
	f.handlers = &sftp.Handlers{FileGet: bigFS{}, FilePut: bigFS{}, FileCmd: bigFS{}, FileList: bigFS{}}
	f.start()
	f.trust(t)
	SFTP.SaveLogin(f.hostPort(), "bob", Secret("ppw"))
	dir := t.TempDir()
	env := &testEnv{ifaces: []Iface{newDialLog().iface("eth", 1)}, main: "eth", finished: make(chan struct{})}
	d := New(env, State{ID: "sb", URL: "sftp://bob@" + f.hostPort() + "/big.bin", Dir: dir, Size: -1})
	d.Start()
	defer d.Stop(StatusPaused)
	if st := settle(d, 8*time.Second); st.Status == StatusCompleted || st.Status == StatusRunning {
		t.Errorf("status %s: %s", st.Status, st.Error)
	}
	if es, _ := os.ReadDir(dir); len(es) != 0 {
		t.Errorf("%d files made for a size that cannot fit", len(es))
	}
}

// A key file is a plain local file of key size: a network path, a device name
// and a huge file are refused (a network path would send the user's Windows
// login to that server, a device may never end). 2 MiB stands for the 1 GiB
// file: the cap is 1 MiB.
func TestSFTPKeyFileMustBeAPlainSmallLocalFile(t *testing.T) {
	t.Parallel()
	big := filepath.Join(t.TempDir(), "big.key")
	if err := os.WriteFile(big, make([]byte, 2<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{`\\evil.example\share\id_ed25519`, "//evil.example/share/id_ed25519", "NUL", "CON", `\\.\NUL`, big, filepath.Join(t.TempDir(), "missing")} {
		if _, err := sftpAuth("k"+file+"\n", nil); err == nil || !strings.Contains(err.Error(), "key file") {
			t.Errorf("key file %q: %v, want refused", file, err)
		}
	}
	ok := filepath.Join(t.TempDir(), "small.key")
	os.WriteFile(ok, []byte("not a key"), 0o600)
	if _, err := sftpAuth("k"+ok+"\n", nil); err == nil || !strings.Contains(err.Error(), "not usable") {
		t.Errorf("a small plain file is read (and fails to parse): %v", err)
	}
}

// The host key and login stores are keyed by host:port, with one spelling per server.
func TestSFTPHostPortHasOneSpelling(t *testing.T) {
	t.Parallel()
	for _, group := range [][]string{
		{"sftp://bob@Example.COM/x", "sftp://bob@example.com:22/x", "sftp://bob@EXAMPLE.com:22/y"},
		{"sftp://bob@[::1]/x", "sftp://bob@[0:0:0:0:0:0:0:1]:22/x", "sftp://bob@[0000::0001]/x"},
		{"sftp://bob@192.0.2.1/x", "sftp://bob@192.0.2.1:22/x"},
	} {
		var first string
		for _, raw := range group {
			hp, _, _, err := sftpTarget(raw)
			if err != nil {
				t.Fatal(err)
			}
			_, _, hp2, _, err := SplitSFTP(raw, "", "")
			if err != nil || hp2 != hp {
				t.Fatalf("%s: SplitSFTP %q (%v) and sftpTarget %q differ", raw, hp2, err, hp)
			}
			if first == "" {
				first = hp
			} else if hp != first {
				t.Errorf("%s is %q, but %s is %q", raw, hp, group[0], first)
			}
		}
	}
	if hp, _, _, _ := sftpTarget("sftp://bob@Example.COM/x"); hp != "example.com:22" {
		t.Errorf("canonical form %q, want example.com:22", hp)
	}
}
