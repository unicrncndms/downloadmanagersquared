package download

import (
	"bufio"
	"net"
	"testing"
	"time"
)

// ftpWith is a control connection whose server answers every command with
// data and then goes quiet (closed on cleanup), so a parser sees any bytes.
func ftpWith(t *testing.T, data []byte) *ftpConn {
	t.Helper()
	cl, sv := net.Pipe()
	t.Cleanup(func() { cl.Close(); sv.Close() })
	time.AfterFunc(20*time.Millisecond, func() { sv.Close() }) // a reply that never ends is read as cut off
	go func() {
		rd := bufio.NewReader(sv)
		for {
			if _, err := rd.ReadSlice('\n'); err != nil {
				return
			}
			sv.SetWriteDeadline(time.Now().Add(time.Second))
			if _, err := sv.Write(data); err != nil {
				return
			}
		}
	}()
	return &ftpConn{raw: cl, ctl: cl, rd: bufio.NewReaderSize(cl, 4096), stop: func() bool { return true }}
}

// FuzzFTPReply: any bytes from an FTP server as a reply: no panic, an answer
// within the time given, and a reply it accepts has a three-digit code.
// Run: go test -run=^$ -fuzz=FuzzFTPReply
func FuzzFTPReply(f *testing.F) {
	for _, s := range []string{"220 hi\r\n", "211-a\r\n b\r\n211 end\r\n", "", "99", "abc\r\n", "150-\r\n150 \r\n", "227 (1,2,3,4,5,6)\r\n"} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		c := ftpWith(t, b)
		c.ctl.Write([]byte("NOOP\r\n"))
		start := time.Now()
		r, err := c.replyWithin(200 * time.Millisecond)
		if time.Since(start) > 2*time.Second {
			t.Fatalf("reply took %v", time.Since(start))
		}
		if err == nil && (r.code < 0 || r.code > 999) {
			t.Fatalf("code %d", r.code)
		}
	})
}

// FuzzFTPStat: any answer to SIZE and MDTM: no panic, a size is never below -1.
// Run: go test -run=^$ -fuzz=FuzzFTPStat
func FuzzFTPStat(f *testing.F) {
	for _, s := range []string{"213 1234\r\n", "213 20260102030405\r\n", "550 no\r\n", "213 \r\n", "213 -5\r\n", "213 99999999999999999999\r\n"} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		c := ftpWith(t, b)
		c.ctl.SetDeadline(time.Now().Add(time.Second))
		size, _, err := c.stat("x")
		if err == nil && size < -1 {
			t.Fatalf("size %d", size)
		}
	})
}

// The reply that once panicked the reader: "001-" then a one-byte line. Not
// through ftpWith's timers: the bytes are all in the pipe before the read.
func TestAShortLineAfterACodeLike001IsAnErrorNotAPanic(t *testing.T) {
	t.Parallel()
	cl, sv := net.Pipe()
	defer cl.Close()
	go func() {
		sv.Write([]byte("001-\r\n1\r\n"))
		sv.Close()
	}()
	c := &ftpConn{raw: cl, ctl: cl, rd: bufio.NewReaderSize(cl, 4096), stop: func() bool { return true }}
	if _, err := c.replyWithin(2 * time.Second); err == nil {
		t.Fatal("a reply with the code 001 was taken")
	}
}
