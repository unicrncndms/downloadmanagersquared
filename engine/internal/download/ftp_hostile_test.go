package download

import (
	"bufio"
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// Hostile FTP servers and links (security test ticket 06). The login kept
// after completion (P-FTPLOGIN) is TestFTPLoginFromTheLinkStaysOutOfIt.

// scriptFTP is an FTP server whose replies a test scripts: reply returns the
// raw text for a command ("" for the default), send writes a transfer's data.
type scriptFTP struct {
	ln     net.Listener
	banner string
	size   string
	reply  func(cmd, arg string) string
	send   func(dc net.Conn)

	mu   sync.Mutex
	cmds []string
}

func newScriptFTP(t *testing.T) *scriptFTP {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &scriptFTP{ln: ln, banner: "220 hi\r\n", size: "100"}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go s.session(c)
		}
	}()
	return s
}

func (s *scriptFTP) url(path string) string {
	return "ftp://" + s.ln.Addr().String() + "/" + path
}

func (s *scriptFTP) did(prefix string) bool { return s.count(prefix) > 0 }
func (s *scriptFTP) count(prefix string) (n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.cmds {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

func (s *scriptFTP) session(c net.Conn) {
	defer c.Close()
	io_ := func(x string) { c.Write([]byte(x)) }
	io_(s.banner)
	rd := bufio.NewReader(c)
	var pasv net.Listener
	for {
		line, err := rd.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		s.mu.Lock()
		s.cmds = append(s.cmds, line)
		s.mu.Unlock()
		cmd, arg, _ := strings.Cut(line, " ")
		cmd = strings.ToUpper(cmd)
		if s.reply != nil {
			if r := s.reply(cmd, arg); r != "" {
				io_(r)
				continue
			}
		}
		switch cmd {
		case "USER":
			io_("331 pw\r\n")
		case "PASS":
			io_("230 in\r\n")
		case "TYPE":
			io_("200 ok\r\n")
		case "SIZE":
			io_("213 " + s.size + "\r\n")
		case "MDTM":
			io_("500 no\r\n")
		case "REST":
			io_("350 ok\r\n")
		case "EPSV":
			if pasv != nil {
				pasv.Close()
			}
			pasv, _ = net.Listen("tcp", "127.0.0.1:0")
			io_(fmt.Sprintf("229 ok (|||%d|)\r\n", pasv.Addr().(*net.TCPAddr).Port))
		case "RETR":
			if pasv == nil {
				io_("425 no\r\n")
				continue
			}
			dc, err := pasv.Accept()
			pasv.Close()
			pasv = nil
			if err != nil {
				io_("425 no\r\n")
				continue
			}
			io_("150 go\r\n")
			if s.send != nil {
				s.send(dc)
			}
			dc.Close()
			io_("226 done\r\n")
		case "QUIT":
			io_("221 bye\r\n")
			return
		default:
			io_("502 no\r\n")
		}
	}
}

func plainDial(ctx context.Context, network, addr string) (net.Conn, error) {
	return (&net.Dialer{}).DialContext(ctx, network, addr)
}

func TestFTPPathWithLineBreaksIsRefusedBeforeAnyCommand(t *testing.T) {
	t.Parallel()
	s := newScriptFTP(t)
	for _, p := range []string{"a%0d%0aDELE%20x", "a%0aDELE%20x", "a%0dDELE%20x"} {
		if _, err := testFTPProbe(context.Background(), plainDial, Link{URL: s.url(p)}, ""); err == nil {
			t.Errorf("%s: probed", p)
		}
	}
	if s.did("DELE") || s.did("SIZE") || s.did("RETR") {
		t.Errorf("the server saw %q", s.cmds)
	}
}

func TestFTPLoginWithLineBreaksIsRefused(t *testing.T) {
	t.Parallel()
	s := newScriptFTP(t)
	for _, login := range []string{"us%0d%0aDELE%20x:pw", "bob:p%0d%0aDELE%20x", "bob:p%0aDELE"} {
		if _, err := testFTPProbe(context.Background(), plainDial, Link{URL: s.url("f.bin")}, login); err == nil {
			t.Errorf("login %q was sent", login)
		}
	}
	if s.did("DELE") {
		t.Errorf("an injected command reached the server: %q", s.cmds)
	}
}

func TestFTPRepliesPastTheLimitFailTheConnection(t *testing.T) {
	t.Parallel()
	long := newScriptFTP(t)
	long.banner = "220 " + strings.Repeat("a", 5000) + "\r\n"
	lines := newScriptFTP(t)
	lines.banner = strings.Repeat("220-more\r\n", 201) + "220 end\r\n"
	for name, s := range map[string]*scriptFTP{"a 5000 byte line": long, "201 continuation lines": lines} {
		u, _ := url.Parse(s.url("f.bin"))
		if c, err := ftpDial(context.Background(), plainDial, u, ""); err == nil {
			c.quit()
			t.Errorf("%s: connected", name)
		} else if !strings.Contains(err.Error(), "too long") {
			t.Errorf("%s: %v", name, err)
		}
		if s.did("USER") {
			t.Errorf("%s: logged in", name)
		}
	}
}

// A hostile PASV or EPSV reply never makes a data connection to another host
// or to a port that is not one: only the control connection's own address is dialed.
func TestFTPPassiveRepliesNeverLeadElsewhere(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, epsv, pasv string
		wantPort         string // "": refused before any data connection
	}{
		{"EPSV port 0, PASV port 0", "229 x (|||0|)\r\n", "227 x (1,2,3,4,0,0)\r\n", ""},
		{"EPSV port 65536", "229 x (|||65536|)\r\n", "227 x (1,2,3,4,0,0)\r\n", ""},
		{"EPSV port not a number", "229 x (|||abc|)\r\n", "227 x (1,2,3,4,0,0)\r\n", ""},
		{"PASV port too big", "500 no\r\n", "227 x (10,0,0,5,999,999)\r\n", ""},
		{"PASV not understood", "500 no\r\n", "227 x nothing\r\n", ""},
		{"PASV names another host", "500 no\r\n", "227 x (10,0,0,5,7,208)\r\n", "2000"},
		{"EPSV with another delimiter", "229 x (!!!2000!)\r\n", "500 no\r\n", "2000"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newScriptFTP(t)
			s.reply = func(cmd, arg string) string {
				switch cmd {
				case "EPSV":
					return c.epsv
				case "PASV":
					return c.pasv
				}
				return ""
			}
			var mu sync.Mutex
			var dialed []string
			dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
				mu.Lock()
				defer mu.Unlock()
				dialed = append(dialed, addr)
				if len(dialed) == 1 {
					return plainDial(ctx, network, addr)
				}
				return nil, fmt.Errorf("refused in the test")
			}
			u, _ := url.Parse(s.url("f.bin"))
			conn, err := ftpDial(context.Background(), dial, u, "")
			if err != nil {
				t.Fatal(err)
			}
			defer conn.quit()
			if data, err := conn.passive(context.Background()); err == nil {
				data.Close()
				t.Fatal("a data connection was made")
			}
			mu.Lock()
			defer mu.Unlock()
			for _, a := range dialed[1:] {
				host, port, _ := net.SplitHostPort(a)
				if host != "127.0.0.1" || port != c.wantPort {
					t.Errorf("data connection to %s, want 127.0.0.1:%s", a, c.wantPort)
				}
			}
			if c.wantPort == "" && len(dialed) != 1 {
				t.Errorf("dialed %v for a reply that is no port", dialed)
			}
		})
	}
}

// A SIZE that does not fit is not believed (-1: unknown); one that fits but
// not the disk is refused before a file is made.
func TestFTPHugeSizes(t *testing.T) {
	t.Parallel()
	for _, sz := range []string{"9223372036854775808", "-5", "99999999999999999999"} {
		s := newScriptFTP(t)
		s.size = sz
		u, _ := url.Parse(s.url("f.bin"))
		c, err := ftpDial(context.Background(), plainDial, u, "")
		if err != nil {
			t.Fatal(err)
		}
		if size, _, err := c.stat("f.bin"); err != nil || size != -1 {
			t.Errorf("SIZE %s: %d, %v, want unknown", sz, size, err)
		}
		c.quit()
	}
	s := newScriptFTP(t)
	s.size = "9223372036854775807"
	dir := t.TempDir()
	env := &testEnv{ifaces: []Iface{newDialLog().iface("eth", 1)}, main: "eth", finished: make(chan struct{})}
	d := New(env, ftpState("big", s.url("f.bin"), dir))
	d.Start()
	defer d.Stop(StatusPaused)
	if st := settle(d, 5*time.Second); st.Status == StatusCompleted || st.Status == StatusRunning {
		t.Errorf("status %s", st.Status)
	}
	if es, _ := os.ReadDir(dir); len(es) != 0 {
		t.Errorf("%d files made for a size that cannot fit", len(es))
	}
}

// A server that sends more than its SIZE: only SIZE bytes are written.
func TestFTPMoreBytesThanSizeAreNotWritten(t *testing.T) {
	t.Parallel()
	s := newScriptFTP(t)
	s.send = func(dc net.Conn) { dc.Write([]byte(strings.Repeat("x", 5000))) }
	dir := t.TempDir()
	env := &testEnv{ifaces: []Iface{newDialLog().iface("eth", 1)}, main: "eth", finished: make(chan struct{})}
	d := New(env, ftpState("more", s.url("f.bin"), dir))
	d.Start()
	defer d.Stop(StatusPaused)
	st := settle(d, 10*time.Second)
	// Pinned: the first SIZE bytes are taken, the rest is ignored, and the download completes.
	b, err := os.ReadFile(filepath.Join(dir, "f.bin"))
	if st.Status != StatusCompleted || err != nil || len(b) != 100 {
		t.Fatalf("status %s (%s), %d bytes, %v; want 100", st.Status, st.Error, len(b), err)
	}
}

// A data connection that is opened (150) and then silent is cut at the stall timeout and tried again.
func TestFTPSilentDataConnectionStalls(t *testing.T) {
	old := stallTimeout
	stallTimeout = 200 * time.Millisecond
	defer func() { stallTimeout = old }()
	s := newScriptFTP(t)
	s.send = func(dc net.Conn) { time.Sleep(500 * time.Millisecond) }
	env := &testEnv{ifaces: []Iface{newDialLog().iface("eth", 1)}, main: "eth", finished: make(chan struct{})}
	d := New(env, ftpState("silent", s.url("f.bin"), t.TempDir()))
	d.Start()
	defer d.Stop(StatusPaused)
	if st := settle(d, 4*time.Second); st.Status == StatusCompleted {
		t.Fatal("completed")
	}
	if n := s.count("RETR"); n < 2 {
		t.Errorf("%d RETR: the silent transfer was not cut and tried again", n)
	}
}

func TestFTPSWithACertificateForAnotherNameFails(t *testing.T) {
	cert, pool := selfSigned(t) // for 127.0.0.1 only
	oldRoots := ftpRoots
	t.Cleanup(func() { ftpRoots = oldRoots })
	ftpRoots = pool
	f := newFakeFTP(t, randomData(1<<20))
	f.tlsCfg = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
	f.start()
	r, err := testFTPProbe(context.Background(), plainDial, Link{URL: "ftps://localhost:" + f.port() + "/big.bin"}, "")
	if err != nil || !strings.Contains(r.fail, "certificate") {
		t.Fatalf("probe: %+v, %v; want the link failed on its certificate", r, err)
	}
	if f.logins != 0 {
		t.Error("logged in over a connection whose certificate is for another name")
	}
}

// A refused AUTH TLS, PBSZ or PROT P ends the link; nothing is sent in clear text after it.
func TestFTPSNeverFallsBackToClearText(t *testing.T) {
	cert, pool := selfSigned(t)
	oldRoots := ftpRoots
	t.Cleanup(func() { ftpRoots = oldRoots })
	ftpRoots = pool
	noTLS := newFakeFTP(t, nil) // answers AUTH with 502
	noTLS.start()
	noProt := newFakeFTP(t, nil)
	noProt.tlsCfg = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
	noProt.refuseProt = true
	noProt.start()
	for name, f := range map[string]*fakeFTP{"AUTH TLS refused": noTLS, "PROT P refused": noProt} {
		r, err := testFTPProbe(context.Background(), plainDial, Link{URL: "ftps://127.0.0.1:" + f.port() + "/big.bin"}, "")
		if err != nil || r.status == 200 || r.msg == "" {
			t.Errorf("%s: probe %+v, %v; want a refusal", name, r, err)
		}
		if f.logins != 0 {
			t.Errorf("%s: USER was sent", name)
		}
	}
}
