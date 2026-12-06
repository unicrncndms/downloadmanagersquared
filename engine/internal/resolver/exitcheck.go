package resolver

// What this is for: a line in the log saying whether a resolver window leaves from the same address as its connection's proxy (the window's page can bypass a SOCKS proxy in ways the engine's own requests do not).

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"strings"
	"time"

	"golang.org/x/net/proxy"
)

// exitTraceURL answers with the address it was asked from ("ip=..."). Cloudflare
// already answers the engine's public-address lookups.
const exitTraceURL = "https://1.1.1.1/cdn-cgi/trace"

// ProbeExit logs once for a new context: the address the browser's pages leave
// from, the address the same proxy gives the engine, and whether they match.
// With the log's privacy on, the addresses are scrubbed but the verdict stays.
func ProbeExit(d *Driver, contextID, name string, socksPort int) {
	viaProxy := exitViaProxy(socksPort)
	viaPage := exitInPage(d, contextID)
	verdict := "the same"
	switch {
	case viaProxy == "" || viaPage == "":
		verdict = "unknown (a lookup failed)"
	case viaProxy != viaPage:
		verdict = "DIFFERENT: the window does not leave through its connection"
	}
	log.Printf("resolver: exit address for %s: window %s, proxy %s: %s", name, orNone(viaPage), orNone(viaProxy), verdict)
}

func orNone(s string) string {
	if s == "" {
		return "?"
	}
	return s
}

// traceIP is the address in a trace answer.
func traceIP(body string) string {
	for _, l := range strings.Split(body, "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(l), "ip="); ok {
			return v
		}
	}
	return ""
}

func exitViaProxy(socksPort int) string {
	dialer, err := proxy.SOCKS5("tcp", fmt.Sprintf("127.0.0.1:%d", socksPort), nil, proxy.Direct)
	if err != nil {
		return ""
	}
	cd, ok := dialer.(proxy.ContextDialer)
	if !ok {
		return ""
	}
	c := &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{
		DialContext:     func(ctx context.Context, n, a string) (net.Conn, error) { return cd.DialContext(ctx, n, a) },
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12},
	}}
	resp, err := c.Get(exitTraceURL)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	return traceIP(string(b))
}

// exitInPage opens the trace address in a hidden window of the context and reads it.
func exitInPage(d *Driver, contextID string) string {
	tab, err := d.Open(contextID, exitTraceURL, false)
	if err != nil {
		return ""
	}
	defer d.Close(tab)
	s := d.session(tab)
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(300 * time.Millisecond) {
		r, err := d.call(s, "Runtime.evaluate", map[string]any{"expression": "document.body ? document.body.innerText : ''", "returnByValue": true})
		if err != nil {
			return ""
		}
		var v struct{ Result struct{ Value string } }
		json.Unmarshal(r, &v)
		if ip := traceIP(v.Result.Value); ip != "" {
			return ip
		}
	}
	return ""
}
