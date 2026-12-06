package netif

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The places in the engine's code that can open an outbound connection, by
// file, as the privacy map names them. A new one fails this test until it is
// added here and reviewed: does it leave by an interface's Binding or a
// tunnel, and does PRIVACY.md say so?
//
//	netif/binding.go      every download, probe, DNS query, tunnel carrier and port mapping socket
//	netif/stun.go         the STUN query (the "Test if they are separate lines" click)
//	tunnel/tunnel.go      what goes inside a tunnel
//	pia/pia.go            PIA's login, server list and key calls, through the line asked for
//	portmap/portmap.go    the router's NAT-PMP and UPnP, through the interface's own sockets
//	update/update.go      the update check and download, through the main path
//	update/signature.go   the release signature, through the same client as the download
//	download/http_fetcher.go  HTTP probes and reads, through the download's own clients
//	engine/add.go         the landing page fetch, through the chosen path's client
//	torrent/session.go    peers and trackers, through each line's own dialer
//	socks/socks.go        the local SOCKS proxy: listens on loopback, dials the chosen path
//	engine/settings.go    the torrent port probe: listens only
//	window/window.go      the Downloads window's bridge (WebView2 is Microsoft's, not listed)
//	cdp/launch.go         starts the engine's own Chromium (its traffic is Chromium's)
//	resolver/exitcheck.go compares the Chromium context's exit with a request through its local SOCKS proxy
//	install/, winutil/    start local programs (installer, browser, explorer); no network of their own
var outboundFiles = map[string][]string{
	"install/install.go":       {"exec"},
	"winutil/browser.go":       {"exec"},
	"winutil/process.go":       {"exec"},
	"winutil/winutil.go":       {"exec"},
	"cdp/launch.go":            {"exec"},
	"download/http_fetcher.go": {"request"},
	"engine/add.go":            {"request"},
	"engine/settings.go":       {"listen"},
	"netif/binding.go":         {"client", "dialer", "listen", "resolver", "transport"},
	"netif/stun.go":            {"resolve"},
	"pia/pia.go":               {"client", "request", "transport"},
	"portmap/portmap.go":       {"request"},
	"resolver/exitcheck.go":    {"client", "transport"},
	"socks/socks.go":           {"listen"},
	"torrent/session.go":       {"resolve"},
	"tunnel/tunnel.go":         {"listen"},
	"update/update.go":         {"request"},
	"update/signature.go":      {"request"},
	"vpn/vpntest/vpntest.go":   {"listen"},
}

var outboundPatterns = map[string]*regexp.Regexp{
	"client":    regexp.MustCompile(`&http\.Client\{`),
	"transport": regexp.MustCompile(`&http\.Transport\{`),
	"request":   regexp.MustCompile(`http\.NewRequest`),
	"dialer":    regexp.MustCompile(`net\.Dialer\{`),
	"listen":    regexp.MustCompile(`net\.(Listen|ListenPacket|ListenConfig)\b|\.ListenUDP\(|\.ListenTCP\(`),
	"resolver":  regexp.MustCompile(`&net\.Resolver\{`),
	"resolve":   regexp.MustCompile(`net\.ResolveUDPAddr`),
	"exec":      regexp.MustCompile(`exec\.Command`),
}

// Never, anywhere: these ride the default route and the default client.
var neverOutbound = regexp.MustCompile(`\bhttp\.(Get|Post|PostForm|Head|DefaultClient|DefaultTransport)\b|\bnet\.(Dial|DialTimeout|DialTCP|DialUDP|LookupHost|LookupIP|LookupAddr)\(`)

func TestNoOutboundCallExistsOutsideTheNamedOnes(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..", "..")
	got := map[string][]string{}
	filepath.WalkDir(filepath.Join(root, "internal"), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		rel, _ := filepath.Rel(filepath.Join(root, "internal"), p)
		rel = filepath.ToSlash(rel)
		if strings.Contains(rel, "/files/") || strings.HasPrefix(rel, "netif/netiftest/") {
			return nil
		}
		b, _ := os.ReadFile(p)
		for name, re := range outboundPatterns {
			if re.Match(b) {
				got[rel] = append(got[rel], name)
			}
		}
		if m := neverOutbound.Find(b); m != nil {
			t.Errorf("%s uses %s: it leaves by the default route, not by a line the user chose", rel, m)
		}
		slices.Sort(got[rel])
		return nil
	})
	for f, names := range got {
		if !slices.Equal(names, outboundFiles[f]) {
			t.Errorf("%s has outbound calls %v, the reviewed list says %v: update outbound_test.go once reviewed", f, names, outboundFiles[f])
		}
	}
	for f, names := range outboundFiles {
		if _, ok := got[f]; !ok {
			t.Errorf("%s is on the list (%v) but has none: remove it", f, names)
		}
	}
}
