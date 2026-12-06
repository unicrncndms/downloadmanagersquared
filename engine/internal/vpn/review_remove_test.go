package vpn

import (
	"os"
	"testing"

	"golang.org/x/sys/windows"

	"downloadmanagersquared/engine/internal/paths"
)

func TestRemoveLockedConfigKeepsTunnelAndPort(t *testing.T) {
	r, _ := importedTunnel(t, Options{})
	r.waitUp(t)
	if err := r.SetForwardedPort("lo", 41000); err != nil {
		t.Fatal(err)
	}
	path := r.imported.file("lo")
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	if err := r.Remove("lo"); err == nil {
		t.Fatal("removing a locked config succeeded")
	}
	if _, ok := r.Up(paths.Tunnel("lo")); !ok {
		t.Fatal("failed removal stopped the tunnel")
	}
	if got := typedPort(t, r); got != 41000 {
		t.Fatalf("port = %d", got)
	}
	if _, err := os.Stat(r.imported.optionsFile("lo")); err != nil {
		t.Fatalf("saved port lost: %v", err)
	}
}
