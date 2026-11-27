package tunnel

import (
	"testing"
	"time"
)

// FuzzParseConf: a WireGuard .conf (from a provider, or pasted) gives a Config
// or an error, within a second, and never panics.
// Run: go test -run=^$ -fuzz=FuzzParseConf
func FuzzParseConf(f *testing.F) {
	key := "YAnz5TF+lXXJte14tji3zlMNq+hd2rYUIgJBgB3fBmk="
	f.Add("[Interface]\nPrivateKey = " + key + "\nAddress = 10.0.0.2/32, fd00::2/128\nDNS = 10.0.0.1\n[Peer]\nPublicKey = " + key + "\nEndpoint = 1.2.3.4:51820\nAllowedIPs = 0.0.0.0/0, ::/0\nPersistentKeepalive = 25\n")
	f.Add("[Interface]\nPrivateKey = x\n[Peer]\nEndpoint = [::1]:99999\nAllowedIPs = 1.2.3.4/33\n")
	f.Add("[Interface]\nMTU = 99999999999\nAddress = 10.0.0.2/0\n[Peer]\n[Peer]\n[Peer]\n")
	f.Add("[Interface\nPostUp = calc.exe\n= \n=\n")
	f.Add("")
	f.Fuzz(func(t *testing.T, text string) {
		start := time.Now()
		ParseConf(text)
		if took := time.Since(start); took > time.Second {
			t.Fatalf("took %v", took)
		}
	})
}
