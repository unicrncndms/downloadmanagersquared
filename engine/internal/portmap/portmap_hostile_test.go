package portmap

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func loGateway(t *testing.T, ssdp int) Gateway {
	t.Helper()
	lo := net.IPv4(127, 0, 0, 1)
	return Gateway{
		IP: lo, Local: lo,
		Listen:   func() (net.PacketConn, error) { return net.ListenPacket("udp4", "127.0.0.1:0") },
		HTTP:     http.DefaultClient,
		ssdpPort: ssdp, pmpPort: closedPort(t),
	}
}

// ssdpAnswering answers every M-SEARCH with raw, and returns its port.
func ssdpAnswering(t *testing.T, raw string) int {
	t.Helper()
	pc := listenUDP(t)
	go func() {
		buf := make([]byte, 2048)
		for {
			_, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			pc.WriteTo([]byte(raw), from)
		}
	}()
	return port(pc.LocalAddr())
}

// upnpRouter is a router on loopback whose description holds desc, with a
// SOAP endpoint that counts what reaches it.
func upnpRouter(t *testing.T, desc func(w http.ResponseWriter)) (gw Gateway, soap *atomic.Int32) {
	t.Helper()
	soap = new(atomic.Int32)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/desc.xml" {
			desc(w)
			return
		}
		soap.Add(1)
		fmt.Fprint(w, "<ok/>")
	}))
	t.Cleanup(srv.Close)
	p := ssdpAnswering(t, "HTTP/1.1 200 OK\r\nLOCATION: "+srv.URL+"/desc.xml\r\n\r\n")
	return loGateway(t, p), soap
}

func service(ctl string) string {
	return `<service><serviceType>urn:schemas-upnp-org:service:WANIPConnection:1</serviceType><controlURL>` + ctl + `</controlURL></service>`
}

func mapUPnPFor(t *testing.T, gw Gateway) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	return mapUPnP(ctx, gw, 6881, time.Hour)
}

func TestAControlURLOnAnotherHostIsRefused(t *testing.T) {
	t.Parallel()
	for _, ctl := range []string{"http://evil.example/ctl", "//evil.example/x", "http://127.0.0.2/ctl", "https://127.0.0.1/ctl"} {
		gw, soap := upnpRouter(t, func(w http.ResponseWriter) {
			fmt.Fprint(w, `<root><device><serviceList>`+service(ctl)+`</serviceList></device></root>`)
		})
		if err := mapUPnPFor(t, gw); err == nil {
			t.Errorf("control URL %q was used", ctl)
		}
		if soap.Load() != 0 {
			t.Errorf("control URL %q got a request", ctl)
		}
	}
}

func TestAControlURLOnTheRouterIsUsed(t *testing.T) {
	t.Parallel()
	for _, ctl := range []string{"/ctl", "ctl", "./a/../ctl"} {
		gw, soap := upnpRouter(t, func(w http.ResponseWriter) {
			fmt.Fprint(w, `<root><device><serviceList>`+service(ctl)+`</serviceList></device></root>`)
		})
		if err := mapUPnPFor(t, gw); err != nil || soap.Load() != 2 {
			t.Errorf("control URL %q: %v, %d requests, want TCP and UDP", ctl, err, soap.Load())
		}
	}
}

// Some routers name an absolute control URL on their own address but another port.
func TestAControlURLOnTheRoutersOtherPortIsUsed(t *testing.T) {
	t.Parallel()
	var soap atomic.Int32
	ctlSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { soap.Add(1); fmt.Fprint(w, "<ok/>") }))
	t.Cleanup(ctlSrv.Close)
	gw, _ := upnpRouter(t, func(w http.ResponseWriter) {
		fmt.Fprint(w, `<root><device><serviceList>`+service(ctlSrv.URL+"/ctl")+`</serviceList></device></root>`)
	})
	if err := mapUPnPFor(t, gw); err != nil || soap.Load() != 2 {
		t.Errorf("%v, %d requests, want TCP and UDP", err, soap.Load())
	}
}

func TestADescriptionOfTenMegabytesAndTwoServicesAreBounded(t *testing.T) {
	t.Parallel()
	// The service sits past the 1 MiB the reader takes.
	gw, soap := upnpRouter(t, func(w http.ResponseWriter) {
		fmt.Fprint(w, `<root><device><pad>`)
		fmt.Fprint(w, strings.Repeat("x", 10<<20))
		fmt.Fprint(w, `</pad><serviceList>`+service("/ctl")+`</serviceList></device></root>`)
	})
	if err := mapUPnPFor(t, gw); err == nil || soap.Load() != 0 {
		t.Errorf("a service after 10 MB was used: %v, %d requests", err, soap.Load())
	}
	// Deep nesting does not stop the reader or blow the stack.
	gw, _ = upnpRouter(t, func(w http.ResponseWriter) {
		fmt.Fprint(w, strings.Repeat("<a>", 100000))
	})
	if err := mapUPnPFor(t, gw); err == nil {
		t.Error("nested nothing gave a mapping")
	}
	// Two services: the first valid one is used, the other never asked.
	var hit []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/desc.xml" {
			fmt.Fprint(w, `<root><serviceList>`+service("/first")+service("/second")+`</serviceList></root>`)
			return
		}
		hit = append(hit, r.URL.Path)
	}))
	defer srv.Close()
	gw = loGateway(t, ssdpAnswering(t, "HTTP/1.1 200 OK\r\nLOCATION: "+srv.URL+"/desc.xml\r\n\r\n"))
	if err := mapUPnPFor(t, gw); err != nil {
		t.Fatal(err)
	}
	for _, p := range hit {
		if p != "/first" {
			t.Errorf("the second service was asked: %v", hit)
		}
	}
}

func TestAnSSDPAnswerOverTwoKiBOrWithAnInjectedLocationIsRefused(t *testing.T) {
	t.Parallel()
	good := httptest.NewServer(http.NotFoundHandler())
	defer good.Close()
	for name, raw := range map[string]string{
		"a header block over 2 KiB": "HTTP/1.1 200 OK\r\nX-Pad: " + strings.Repeat("p", 3000) + "\r\nLOCATION: " + good.URL + "/d.xml\r\n\r\n",
		"a LOCATION with a bare LF": "HTTP/1.1 200 OK\nLOCATION: http://10.1.1.1/\nX: " + good.URL + "\r\n\r\n",
		"a LOCATION with a space":   "HTTP/1.1 200 OK\r\nLOCATION: http://127.0.0.1/ http://evil.example/\r\n\r\n",
	} {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		loc, err := discover(ctx, loGateway(t, ssdpAnswering(t, raw)))
		cancel()
		// Whatever is taken, its host is the router's: the rest of the text is a path on it.
		if u, perr := url.Parse(loc); err == nil && (perr != nil || u.Hostname() != "127.0.0.1" || len(raw) > 2048) {
			t.Errorf("%s: took %q", name, loc)
		}
	}
}

func TestAReplyFromAnotherSourceIsIgnored(t *testing.T) {
	t.Parallel()
	// The real router is silent. Another socket sends the one answer a mapping
	// wants, to the port the request came from.
	router := listenUDP(t)
	imposter := listenUDP(t)
	go func() {
		buf := make([]byte, 64)
		for {
			_, from, err := router.ReadFrom(buf)
			if err != nil {
				return
			}
			resp := make([]byte, 16)
			resp[1] = 128 + buf[1]
			binary.BigEndian.PutUint16(resp[8:], 6881)
			binary.BigEndian.PutUint16(resp[10:], 6881)
			binary.BigEndian.PutUint32(resp[12:], 3600)
			imposter.WriteTo(resp, from)
		}
	}()
	gw := loGateway(t, closedPort(t))
	gw.pmpPort = port(router.LocalAddr())
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if m, err := MapPMP(ctx, gw, UDP, 6881, 6881, time.Hour); err == nil {
		t.Fatalf("an answer from another source was taken: %+v", m)
	}
}

func TestNATPMPAnswersWithAZeroLifetimeOrOddAddressesAreHandledAsStated(t *testing.T) {
	t.Parallel()
	// A lifetime of 0 in the answer to a mapping is no mapping.
	zero := listenUDP(t)
	go func() {
		buf := make([]byte, 64)
		for {
			_, from, err := zero.ReadFrom(buf)
			if err != nil {
				return
			}
			resp := make([]byte, 16)
			resp[1] = 128 + buf[1]
			copy(resp[8:12], buf[4:8]) // internal and external port as asked, lifetime 0
			zero.WriteTo(resp, from)
		}
	}()
	zgw := loGateway(t, closedPort(t))
	zgw.pmpPort = port(zero.LocalAddr())
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if _, err := mapNATPMP(ctx, zgw, 6881, time.Hour); err == nil {
		t.Error("a mapping with a granted lifetime of 0 counted as made")
	}
	// ExternalAddress only tells that NAT-PMP is spoken: 0.0.0.0 and a private
	// address come back as they are, and callers don't treat them as the public one.
	for _, ip := range [][4]byte{{0, 0, 0, 0}, {192, 168, 1, 1}} {
		pc := listenUDP(t)
		go func() {
			buf := make([]byte, 64)
			for {
				_, from, err := pc.ReadFrom(buf)
				if err != nil {
					return
				}
				pc.WriteTo(append([]byte{0, 128, 0, 0, 0, 0, 0, 1}, ip[:]...), from)
			}
		}()
		gw := loGateway(t, closedPort(t))
		gw.pmpPort = port(pc.LocalAddr())
		got, err := ExternalAddress(ctx, gw)
		if err != nil || !got.Equal(net.IP(ip[:])) {
			t.Errorf("external address %v: got %v, %v", ip, got, err)
		}
	}
}

func TestARedirectFromTheRouterIsNotFollowed(t *testing.T) {
	t.Parallel()
	var elsewhere atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		elsewhere.Add(1)
		fmt.Fprint(w, `<root><serviceList>`+service("/ctl")+`</serviceList></root>`)
	}))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+r.URL.Path, http.StatusFound)
	}))
	defer srv.Close()
	gw := loGateway(t, ssdpAnswering(t, "HTTP/1.1 200 OK\r\nLOCATION: "+srv.URL+"/desc.xml\r\n\r\n"))
	if err := mapUPnPFor(t, gw); err == nil || elsewhere.Load() != 0 {
		t.Fatalf("err %v, the redirect target was reached %d times", err, elsewhere.Load())
	}
}

func TestRemoveDeletesTheMappingOverNATPMPOrUPnP(t *testing.T) {
	t.Parallel()
	for name, r := range map[string]*router{"NAT-PMP": newRouter(t, true, false), "UPnP": newRouter(t, false, true)} {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		if err := Remove(ctx, r.gw, 6881); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		cancel()
		if m := strings.Join(r.mappings(), ", "); !strings.Contains(m, "TCP 6881 deleted") || !strings.Contains(m, "UDP 6881 deleted") {
			t.Errorf("%s: router did %q, want TCP and UDP 6881 deleted", name, m)
		}
	}
}
