package engine

import (
	"strings"
	"testing"

	"downloadmanagersquared/engine/internal/download"
)

// When the VPN drops under VPN only, the user hears it once (balloon, and
// vpnDown for the pages' banner), and once more when downloads go on; not at
// engine start while the tunnels are still connecting.
func TestTheVPNDropIsToldOnceAndTheReturnToo(t *testing.T) {
	dir := t.TempDir()
	e, err := open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	var said, msgs []string
	was := notify
	notify = func(title, msg string, _ func()) { said = append(said, title); msgs = append(msgs, msg) }
	defer func() { notify = was }()

	id, err := e.Add(AddRequest{URL: "https://example.com/big.iso", VPN: "vpn"})
	if err != nil {
		t.Fatal(err)
	}
	e.schedule() // no tunnel: it waits for one
	j, _ := e.queue.Get(id)
	if !j.WaitingForVPN() {
		t.Fatalf("not waiting for the VPN: %+v", j.Summary())
	}
	if len(said) != 0 || e.snapshotVPNDown() {
		t.Fatalf("told at start, before any tunnel was up: %v", said)
	}
	e.noticeVPN(true, true)   // a tunnel came up (the download hasn't resumed yet)
	e.noticeVPN(false, false) // and dropped again
	e.noticeVPN(false, false)
	if len(said) != 1 || said[0] != "VPN disconnected" || !e.snapshotVPNDown() {
		t.Fatalf("after the drop: %v, vpnDown %v", said, e.snapshotVPNDown())
	}
	if !strings.Contains(msgs[0], "Downloads that use only the VPN stopped") || strings.Contains(msgs[0], "All") {
		t.Fatalf("the drop says %q: only VPN-only downloads stop", msgs[0])
	}
	j.Resume()
	defer j.Stop(download.StatusPaused)
	e.noticeVPN(true, true)
	e.noticeVPN(true, true)
	if len(said) != 2 || said[1] != "VPN connected again" || e.snapshotVPNDown() {
		t.Fatalf("after the return: %v, vpnDown %v", said, e.snapshotVPNDown())
	}
}

func (e *Engine) snapshotVPNDown() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.vpnDown
}
