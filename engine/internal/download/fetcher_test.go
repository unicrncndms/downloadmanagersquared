package download

import (
	"context"
	"net/http"
	"testing"
)

func testHTTPProbe(ctx context.Context, client *http.Client, link Link, ua string) (probeResult, error) {
	d := &Download{st: State{UserAgent: ua}}
	return fetcherFor(d, Iface{Client: client}, link).probe(ctx)
}

func testFTPProbe(ctx context.Context, dial dialFunc, link Link, login string) (probeResult, error) {
	d := &Download{st: State{Login: Secret(login)}}
	return fetcherFor(d, Iface{Dial: dial}, link).probe(ctx)
}

func testSFTPProbe(ctx context.Context, link Link) (probeResult, error) {
	d := &Download{env: &testEnv{}}
	return fetcherFor(d, Iface{Dial: plainDial}, link).probe(ctx)
}

func TestSchemeOf(t *testing.T) {
	for url, want := range map[string]LinkScheme{
		"http://host/file": SchemeHTTP, "https://host/file": SchemeHTTP,
		"FTP://host/file": SchemeFTP, "fTpS://host/file": SchemeFTP,
		"SfTp://host/file": SchemeSFTP, "sftpx://host/file": SchemeHTTP,
	} {
		if got := SchemeOf(url); got != want {
			t.Errorf("SchemeOf(%q) = %v, want %v", url, got, want)
		}
	}
}
