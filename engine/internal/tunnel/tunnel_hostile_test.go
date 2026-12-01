package tunnel

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

// hostileConf is a valid conf with extra lines spliced into each section.
func hostileConf(t *testing.T, iface, peer string) string {
	t.Helper()
	key, _, _ := GenerateKey()
	_, pub, _ := GenerateKey()
	return fmt.Sprintf("[Interface]\nPrivateKey = %s\nAddress = 10.8.0.2/32\nDNS = 10.8.0.1\n%s\n[Peer]\nPublicKey = %s\nAllowedIPs = 0.0.0.0/0\nEndpoint = 1.2.3.4:51820\n%s\n",
		key, iface, pub, peer)
}

func TestPostUpPreUpAndTableLinesAreIgnoredNeverRun(t *testing.T) {
	t.Parallel()
	conf := hostileConf(t, "PreUp = calc.exe\nPostUp = cmd /c calc\nPostDown = x\nTable = off\nSaveConfig = true", "")
	if _, err := ParseConf(conf); err != nil {
		t.Fatalf("a conf with script lines was refused: %v", err)
	}
	// Nothing in the package may start a process, so those lines have nowhere to go.
	src, err := os.ReadFile("tunnel.go")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(src), `"os/exec"`) || strings.Contains(string(src), "syscall.") {
		t.Fatal("tunnel.go can start a process")
	}
}

func TestAHugeConfIsRefusedOrCapped(t *testing.T) {
	t.Parallel()
	// 10^5 lines, and one line of 1 MiB after a complete conf (the scanner's limit used to end the read silently).
	many := hostileConf(t, strings.Repeat("# filler line\n", 100000), "")
	if _, err := ParseConf(many); err == nil {
		t.Error("a conf of 10^5 lines was accepted")
	}
	long := hostileConf(t, "", "# "+strings.Repeat("x", 1<<20))
	if _, err := ParseConf(long); err == nil {
		t.Error("a conf with a 1 MiB line was accepted")
	}
}

func TestAllowedIPsAreCapped(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	for i := range 100000 {
		fmt.Fprintf(&b, "10.%d.%d.%d/32, ", i>>16&255, i>>8&255, i&255)
	}
	conf := hostileConf(t, "", "AllowedIPs = "+strings.TrimSuffix(b.String(), ", "))
	if cfg, err := ParseConf(conf); err == nil {
		t.Errorf("10^5 allowed prefixes were accepted (%d kept)", len(cfg.AllowedIPs))
	}
	// Within the cap, they all stay.
	var few []string
	for i := range 500 {
		few = append(few, fmt.Sprintf("10.0.%d.%d/32", i>>8, i&255))
	}
	cfg, err := ParseConf(hostileConf(t, "", "AllowedIPs = "+strings.Join(few, ",")))
	if err != nil || len(cfg.AllowedIPs) != 501 { // the 0.0.0.0/0 above is a second line, and it adds
		t.Errorf("500 prefixes: %d kept, %v", len(cfg.AllowedIPs), err)
	}
}

func TestAnAllZeroPresharedKeyIsRefused(t *testing.T) {
	t.Parallel()
	zero := "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
	if _, err := ParseConf(hostileConf(t, "", "PresharedKey = "+zero)); err == nil {
		t.Fatal("an all-zero PresharedKey was accepted: WireGuard reads it as none")
	}
	_, psk, _ := GenerateKey()
	if cfg, err := ParseConf(hostileConf(t, "", "PresharedKey = "+psk)); err != nil || cfg.PresharedKey == nil {
		t.Fatalf("a real PresharedKey: %v", err)
	}
}

// Where an endpoint or a DNS server may point is the user's call: a WireGuard
// server on their own LAN is a real setup, and the tests run on loopback. The
// parser keeps what the conf says, and this pins that; whether to warn is
// in the bug ticket st-24-vpn-conf-local-endpoint-and-dns.md.
func TestEndpointAndDNSInsideTheLANAreKeptAsWritten(t *testing.T) {
	t.Parallel()
	for _, ep := range []string{"127.0.0.1:51820", "192.168.1.1:51820", "localhost:51820"} {
		conf := strings.Replace(hostileConf(t, "DNS = 192.168.1.1, 127.0.0.1", ""), "Endpoint = 1.2.3.4:51820", "Endpoint = "+ep, 1)
		cfg, err := ParseConf(conf)
		if err != nil || cfg.Endpoint != ep || len(cfg.DNS) != 3 {
			t.Errorf("endpoint %s: %+v, %v", ep, cfg, err)
		}
	}
}

// The settings page warns on a tunnel that points at this computer or the LAN.
func TestLocalNoteNamesAnEndpointOrDNSOnThisComputerOrTheLAN(t *testing.T) {
	t.Parallel()
	for _, ep := range []string{"127.0.0.1:51820", "192.168.1.1:51820", "localhost:51820", "[::1]:51820"} {
		cfg, err := ParseConf(strings.Replace(hostileConf(t, "", ""), "Endpoint = 1.2.3.4:51820", "Endpoint = "+ep, 1))
		if err != nil || cfg.LocalNote() == "" {
			t.Errorf("endpoint %s: note %q, %v", ep, cfg.LocalNote(), err)
		}
	}
	for _, dns := range []string{"127.0.0.1", "192.168.1.1", "169.254.1.1"} {
		cfg, err := ParseConf(hostileConf(t, "DNS = "+dns, ""))
		if err != nil || cfg.LocalNote() == "" {
			t.Errorf("DNS %s: note %q, %v", dns, cfg.LocalNote(), err)
		}
	}
	cfg, err := ParseConf(hostileConf(t, "DNS = 10.64.0.1", ""))
	if err != nil || cfg.LocalNote() != "" {
		t.Errorf("a public endpoint with the VPN's own DNS: note %q, %v", cfg.LocalNote(), err)
	}
}

func TestAConfWithASecondPeerOrAnIPv6OnlyAddressIsRefused(t *testing.T) {
	t.Parallel()
	if _, err := ParseConf(hostileConf(t, "", "\n[Peer]\nPublicKey = AAAA")); err == nil {
		t.Error("two peers were accepted")
	}
	conf := strings.Replace(hostileConf(t, "", ""), "Address = 10.8.0.2/32", "Address = fd00::2/128", 1)
	if _, err := ParseConf(conf); err == nil {
		t.Error("a conf with no IPv4 address was accepted")
	}
}
