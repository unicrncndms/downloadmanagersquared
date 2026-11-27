package winutil

import (
	"encoding/binary"
	"net"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// fakeTable makes tcpTable answer with rows, asking for a bigger buffer first
// when the one given is too small, as Windows does.
func fakeTable(t *testing.T, rows []tcpRow) *int {
	t.Helper()
	calls := new(int)
	old := tcpTable
	t.Cleanup(func() { tcpTable = old })
	tcpTable = func(buf []byte, size *uint32) windows.Errno {
		*calls++
		need := uint32(4 + len(rows)*int(unsafe.Sizeof(tcpRow{})))
		if uint32(len(buf)) < need {
			*size = need
			return windows.ERROR_INSUFFICIENT_BUFFER
		}
		binary.LittleEndian.PutUint32(buf, uint32(len(rows)))
		for i, r := range rows {
			*(*tcpRow)(unsafe.Pointer(&buf[4+i*int(unsafe.Sizeof(r))])) = r
		}
		return 0
	}
	return calls
}

func row(local, remote *net.TCPAddr, pid uint32) tcpRow {
	enc := func(a *net.TCPAddr) (uint32, uint32) {
		return binary.LittleEndian.Uint32(a.IP.To4()), uint32(uint16(a.Port)<<8 | uint16(a.Port)>>8)
	}
	la, lp := enc(local)
	ra, rp := enc(remote)
	return tcpRow{LocalAddr: la, LocalPort: lp, RemoteAddr: ra, RemotePort: rp, PID: pid}
}

func TestATableOf70000RowsIsReadAndTheOwnerFound(t *testing.T) {
	local := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 50000}
	remote := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 443}
	rows := make([]tcpRow, 70000)
	for i := range rows {
		rows[i] = row(&net.TCPAddr{IP: net.IPv4(10, 0, byte(i>>8), byte(i)), Port: 1000 + i%60000}, remote, uint32(i+1))
	}
	rows[69999] = row(local, remote, 4242)
	calls := fakeTable(t, rows)
	if pid, err := TCPOwnerPID(local, remote); err != nil || pid != 4242 {
		t.Fatalf("owner %d, %v", pid, err)
	}
	if *calls > 5 {
		t.Fatalf("%d calls to read one table", *calls)
	}
}

func TestATableThatKeepsGrowingEndsWithinItsTriesAndAnError(t *testing.T) {
	calls := 0
	old := tcpTable
	t.Cleanup(func() { tcpTable = old })
	tcpTable = func(buf []byte, size *uint32) windows.Errno {
		calls++
		*size = uint32(len(buf)) * 2
		return windows.ERROR_INSUFFICIENT_BUFFER
	}
	_, err := TCPOwnerPID(&net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 1}, &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 2})
	if err == nil || calls != 5 {
		t.Fatalf("%d calls, err %v: want an error after 5", calls, err)
	}
}

func TestAConnectionThatIsNotInTheTableYetIsAnErrorNotAnotherPID(t *testing.T) {
	local := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 50000}
	remote := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 443}
	other := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 50001}
	fakeTable(t, []tcpRow{row(other, remote, 7)})
	if pid, err := TCPOwnerPID(local, remote); err == nil {
		t.Fatalf("attributed to process %d", pid)
	}
}

func TestAnIPv4MappedSourceAddressIsMatched(t *testing.T) {
	local := &net.TCPAddr{IP: net.ParseIP("::ffff:127.0.0.1"), Port: 50000} // 16 bytes
	remote := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 443}
	fakeTable(t, []tcpRow{row(&net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 50000}, remote, 99)})
	if pid, err := TCPOwnerPID(local, remote); err != nil || pid != 99 {
		t.Fatalf("owner %d, %v", pid, err)
	}
}
