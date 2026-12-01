package update

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func sumOf(b []byte) string { h := sha256.Sum256(b); return "sha256:" + hex.EncodeToString(h[:]) }

// serve answers every request with body and points the allowed prefix at it.
func serve(t *testing.T, body []byte) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(body) }))
	old := assetPrefix
	assetPrefix = srv.URL
	t.Cleanup(func() { srv.Close(); assetPrefix = old })
	return srv
}

func mustRefuse(t *testing.T, what string, exe string, err error) {
	t.Helper()
	if err == nil {
		os.RemoveAll(filepath.Dir(exe))
		t.Errorf("%s: no error", what)
	}
}

func TestDownloadDigestForms(t *testing.T) {
	z := makeZip(t, "dms-engine.exe")
	srv := serve(t, z)
	ctx := context.Background()
	sum := sumOf(z)
	// The hex digits are compared case-insensitively; the prefix is not optional.
	upper := "sha256:" + strings.ToUpper(strings.TrimPrefix(sum, "sha256:"))
	exe, _, err := Download(ctx, srv.Client(), srv.URL+"/z", upper)
	if err != nil {
		t.Errorf("an upper-case digest is refused: %v", err)
	} else {
		os.RemoveAll(filepath.Dir(exe))
	}
	for name, d := range map[string]string{
		"no prefix":     strings.TrimPrefix(sum, "sha256:"),
		"other prefix":  "sha512:" + strings.TrimPrefix(sum, "sha256:"),
		"upper prefix":  "SHA256:" + strings.TrimPrefix(sum, "sha256:"),
		"short":         sum[:len(sum)-2],
		"long":          sum + "00",
		"padded":        sum + " ",
		"wrong digest":  sumOf([]byte("other")),
		"all zero":      "sha256:" + strings.Repeat("0", 64),
		"empty digest":  "",
		"prefix only":   "sha256:",
		"hex but not 0": "sha256:" + strings.Repeat("z", 64),
	} {
		exe, _, err := Download(ctx, srv.Client(), srv.URL+"/z", d)
		mustRefuse(t, name, exe, err)
	}
}

func TestDownloadRefusesAnArchiveWithTwoEngines(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, body := range []string{"first", "second"} {
		w, _ := zw.Create("dms-engine.exe")
		w.Write([]byte(body))
	}
	zw.Close()
	srv := serve(t, buf.Bytes())
	exe, _, err := Download(context.Background(), srv.Client(), srv.URL+"/z", sumOf(buf.Bytes()))
	mustRefuse(t, "two dms-engine.exe", exe, err)
}

func TestDownloadIgnoresEntriesThatAreNotExactlyTheEngine(t *testing.T) {
	for _, name := range []string{`..\dms-engine.exe`, "../dms-engine.exe", "dms-engine.exe/", "sub/dms-engine.exe", `sub\dms-engine.exe`, "DMS-ENGINE.EXE", "dms-engine.exe.old", "/dms-engine.exe", `C:\dms-engine.exe`} {
		z := makeZip(t, name)
		srv := serve(t, z)
		exe, _, err := Download(context.Background(), srv.Client(), srv.URL+"/z", sumOf(z))
		mustRefuse(t, name, exe, err)
		srv.Close()
	}
}

// A small zip can hold a huge exe: the extraction stops at the cap, and so
// does a download.
func TestDownloadCapsTheExeAndTheZip(t *testing.T) {
	old := maxZip
	maxZip = 1000
	t.Cleanup(func() { maxZip = old })
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create("dms-engine.exe")
	w.Write(make([]byte, 5000)) // more than 2*maxZip, a few dozen bytes zipped
	zw.Close()
	if buf.Len() > 1000 {
		t.Fatalf("the test zip is %d bytes", buf.Len())
	}
	srv := serve(t, buf.Bytes())
	exe, _, err := Download(context.Background(), srv.Client(), srv.URL+"/z", sumOf(buf.Bytes()))
	mustRefuse(t, "bomb entry", exe, err)

	big := bytes.Repeat([]byte("x"), 1500)
	srv2 := serve(t, big)
	exe, _, err = Download(context.Background(), srv2.Client(), srv2.URL+"/z", sumOf(big))
	mustRefuse(t, "oversized download", exe, err)
}

// The address is checked against the allowed prefix, which holds the host and
// the slash after it: a host that only starts with github.com is not it.
func TestDownloadRefusesAddressesNotOnGitHub(t *testing.T) {
	t.Parallel()
	for _, u := range []string{
		"https://github.com.evil.example/o/r/z", "https://github.com@evil.example/z", "http://github.com/o/r/z",
		"https://GITHUB.com/z", "https://evil.example/https://github.com/z", "//github.com/z", "https://github.com:444@evil.example/z", "",
	} {
		exe, _, err := Download(context.Background(), http.DefaultClient, u, "sha256:"+strings.Repeat("0", 64))
		mustRefuse(t, u, exe, err)
	}
}

// GitHub serves release assets from another host after a redirect, so a
// redirect is followed; what keeps a hijacked one out is the checksum (and the
// signature when decision 11 lands).
func TestDownloadFromARedirectIsStillChecked(t *testing.T) {
	good := makeZip(t, "dms-engine.exe")
	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(makeZip(t, "dms-engine.exe", "extra")) }))
	defer evil.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, evil.URL, http.StatusFound) }))
	defer srv.Close()
	old := assetPrefix
	assetPrefix = srv.URL
	defer func() { assetPrefix = old }()
	exe, _, err := Download(context.Background(), srv.Client(), srv.URL+"/z", sumOf(good))
	mustRefuse(t, "redirect to other bytes", exe, err)
}

// A saved update.json naming an older release, or one that is not a release,
// shows no update.
func TestAnOlderSavedReleaseIsNoUpdate(t *testing.T) {
	t.Parallel()
	for _, s := range []State{
		{Latest: "0.1.0", URL: "https://github.com/o/r/releases/tag/v0.1.0"},
		{Latest: "1.1.0", URL: "https://github.com/o/r/releases/tag/v1.1.0"}, // the same
		{Latest: "1.1.0-rc1", URL: "https://github.com/o/r"},
		{Latest: "-1.0.0", URL: "https://github.com/o/r"},
		{Latest: "01.1.0.0", URL: "https://github.com/o/r"},
	} {
		if v, _, ok := s.Available("1.1.0"); ok {
			t.Errorf("%+v offers %s", s, v)
		}
	}
}
