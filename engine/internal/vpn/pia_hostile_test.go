package vpn

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"downloadmanagersquared/engine/internal/vpn/vpntest"
)

func TestAfterPIALogoutNoLoginOrTokenStaysOnDisk(t *testing.T) {
	t.Parallel()
	f := vpntest.NewPIA(t, false, 1)
	r := piaRig(t, f)
	r.tick(time.Now())
	if err := r.SetPIA("p0123456", "right"); err != nil {
		t.Fatal(err)
	}
	r.waitUp(t)
	if err := r.SetPIA("", ""); err != nil {
		t.Fatal(err)
	}
	var left []string
	filepath.WalkDir(r.dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			left = append(left, p)
		}
		return nil
	})
	if len(left) != 0 {
		t.Fatalf("after logout the folder still holds %v", left)
	}
}
