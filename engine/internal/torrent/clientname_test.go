package torrent

import (
	"os"
	"strings"
	"testing"
)

// What a peer or a tracker is told about us is the stated name and version
// ("DMS² <version>", "DMS2/<version>") and nothing else: PRIVACY.md says so.
// The library's Client exposes no config to read back, so this pins the source
// lines that set them and the switches that keep the client from opening a
// socket of its own. A line's tracker announces leave from that line's own
// sockets (TrackerListenPacket and the publicOnly dialers in newClient; the
// traffic itself: TestMagnetDownloadsThroughTheGivenInterfacesOnly), and peers
// connect in on the line's own listener (TestPeerConnectsInThroughTheInterfacesListener).
func TestPeersAndTrackersAreToldTheStatedClientNameOnly(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile("session.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	for _, want := range []string{
		`c.ExtendedHandshakeClientVersion = "DMS² " + v`,
		`c.HTTPUserAgent = "DMS2/" + v`,
		"c.DisableTCP = true", "c.DisableUTP = true", "c.NoDHT = true",
		"c.NoDefaultPortForwarding = true", "c.DisableWebtorrent = true", "c.ListenPort = 0",
		"c.TrackerListenPacket = func(", "c.TrackerDialContext = publicOnly(",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("session.go no longer has %q: review what peers and trackers learn, then update this test", want)
		}
	}
	for _, field := range []string{"ExtendedHandshakeClientVersion", "HTTPUserAgent", "Bep20", "PeerID"} {
		if n := strings.Count(src, "c."+field+" ="); n > 1 {
			t.Errorf("%s is set %d times", field, n)
		}
	}
}
