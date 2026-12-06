package vpn

import (
	"downloadmanagersquared/engine/internal/paths"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"downloadmanagersquared/engine/internal/tunnel"
	"downloadmanagersquared/engine/internal/winutil"
)

func TestTwoImportsOfOneKeyAtOnceLetOnlyOneIn(t *testing.T) {
	t.Parallel()
	r := newRig(t, Options{})
	r.ifaces = append(r.ifaces, Iface{ID: "wifi", Name: "Wi-Fi"})
	r.tick(time.Now())
	priv, _, _ := tunnel.GenerateKey()
	_, peer, _ := tunnel.GenerateKey()
	conf := fmt.Sprintf("[Interface]\nPrivateKey = %s\nAddress = 10.9.0.2/32\nDNS = 203.0.113.1\n[Peer]\nPublicKey = %s\nAllowedIPs = 0.0.0.0/0\nEndpoint = 127.0.0.1:9\n", priv, peer)
	for round := range 20 {
		errs := make([]error, 2)
		var wg sync.WaitGroup
		for i, id := range []string{"lo", "wifi"} {
			wg.Add(1)
			go func() { defer wg.Done(); errs[i] = r.Import(id, conf) }()
		}
		wg.Wait()
		if (errs[0] == nil) == (errs[1] == nil) {
			t.Fatalf("round %d: imports gave %v and %v, want exactly one refused", round, errs[0], errs[1])
		}
		r.Remove("lo")
		r.Remove("wifi")
	}
}

// A plain-text config in the folder is taken as it is, whatever its endpoint,
// and sealed on load: anyone who can write the folder can change where a
// tunnel goes (ADR 0005 keeps the keys sealed; the folder's rights are the
// guard). Pinned, shared with ticket 22.
func TestAPlainSavedConfWithAnotherEndpointIsLoadedAsWritten(t *testing.T) {
	t.Parallel()
	r := newRig(t, Options{})
	priv, _, _ := tunnel.GenerateKey()
	_, peer, _ := tunnel.GenerateKey()
	conf := fmt.Sprintf("[Interface]\nPrivateKey = %s\nAddress = 10.9.0.2/32\nDNS = 203.0.113.1\n[Peer]\nPublicKey = %s\nAllowedIPs = 0.0.0.0/0\nEndpoint = 198.51.100.7:51820\n", priv, peer)
	f := r.imported.file("lo")
	os.MkdirAll(filepath.Dir(f), 0o755)
	os.WriteFile(f, []byte(conf), 0o600)
	if p := r.open(t); len(p) != 0 {
		t.Fatal(p)
	}
	te := r.tunnels[paths.Tunnel("lo")]
	if te == nil || te.cfg.Endpoint != "198.51.100.7:51820" {
		t.Fatalf("the plain conf was not loaded as written: %+v", te)
	}
	saved, _ := os.ReadFile(f)
	if got, err := winutil.Unprotect(saved); err != nil || string(got) != conf {
		t.Fatalf("sealed %q, %v", got, err)
	}
}
