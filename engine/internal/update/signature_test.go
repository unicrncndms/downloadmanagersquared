package update

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Decision 11 (threat-model-decisions.md): release checksums are signed with a
// key built into the engine, so a hijacked release fails the update.
func TestReleaseSignature(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(nil)
	_, otherPriv, _ := ed25519.GenerateKey(nil)
	old := ReleaseKey
	ReleaseKey = pub
	t.Cleanup(func() { ReleaseKey = old })
	z := makeZip(t, "dms-engine.exe")
	digest := sumOf(z)
	hexSum := strings.TrimPrefix(digest, "sha256:")
	sign := func(k ed25519.PrivateKey, version, asset, sum string) string {
		return base64.StdEncoding.EncodeToString(ed25519.Sign(k, SignedText(version, asset, sum)))
	}
	var body string
	srv := serve(t, nil)
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, body) })
	check := func(sig, sigURL, version string) error {
		body = sig
		return CheckSignature(context.Background(), srv.Client(), Latest{Version: version, Digest: digest, SigURL: sigURL})
	}
	good := srv.URL + "/" + Zip + SigSuffix
	if err := check(sign(priv, "1.2.0", Zip, hexSum), good, "1.2.0"); err != nil {
		t.Fatalf("a good signature: %v", err)
	}
	for name, err := range map[string]error{
		"a valid digest and no signature file": check("", "", "1.2.0"),
		"a signature by another key":           check(sign(otherPriv, "1.2.0", Zip, hexSum), good, "1.2.0"),
		"another version's signature (replay)": check(sign(priv, "1.1.0", Zip, hexSum), good, "1.2.0"),
		"another asset's signature":            check(sign(priv, "1.2.0", "downloadmanagersquared-chromium.zip", hexSum), good, "1.2.0"),
		"another digest's signature":           check(sign(priv, "1.2.0", Zip, strings.Repeat("0", 64)), good, "1.2.0"),
		"a signature from another host":        check(sign(priv, "1.2.0", Zip, hexSum), "https://evil.example/"+Zip+SigSuffix, "1.2.0"),
		"a truncated signature":                check(sign(priv, "1.2.0", Zip, hexSum)[:40], good, "1.2.0"),
		"a base64-garbage signature":           check("!!not base64!!", good, "1.2.0"),
		"an oversized answer":                  check(strings.Repeat("A", 4<<10), good, "1.2.0"),
	} {
		if err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	ReleaseKey = nil
	if check(sign(priv, "1.2.0", Zip, hexSum), good, "1.2.0") == nil {
		t.Error("with no key built in, a signature was accepted")
	}
}

// An older signed release is still refused by the version check before any
// download (engine.downloadAndStart: update.Newer), and its signature names
// its own version, so it can't pass as the newer one (the replay case above).
func TestASignedOlderVersionIsNotNewer(t *testing.T) {
	t.Parallel()
	if Newer("1.1.0", "1.2.0") {
		t.Error("1.1.0 counted as newer than 1.2.0")
	}
}

// The key is built from release.pub, a reviewed file in this repo: a build
// without a real key fails here (and go:embed fails one without the file).
func TestTheReleaseKeyIsBuiltIn(t *testing.T) {
	t.Parallel()
	if ParseKey(releasePub) == nil {
		t.Fatal("internal/update/release.pub is not an Ed25519 public key: run go run ./cmd/release-sign -new -private <file>")
	}
}

// The daily check has no off switch yet (fix ticket audit-2026-11-27-security/13).
func TestAnOffSwitchStopsTheDailyCheck(t *testing.T) {
	t.Parallel()
	t.Skip("feature: no setting turns the daily update check off, see st-29-update-check-off-switch.md")
}

// The folder holding the downloaded exe is the user's to write: the digest of
// the exe should be checked again right before StartDetached.
func TestTheExeIsCheckedAgainBeforeItStarts(t *testing.T) {
	z := makeZip(t, "dms-engine.exe")
	srv := serve(t, z)
	exe, sum, err := Download(context.Background(), srv.Client(), srv.URL+"/z", sumOf(z))
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(filepath.Dir(exe))
	check := func() error {
		f, err := os.Open(exe)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		return CheckExe(f, sum)
	}
	if err := check(); err != nil {
		t.Errorf("the unchanged exe: %v", err)
	}
	os.WriteFile(exe, []byte("swapped"), 0o755)
	if check() == nil {
		t.Error("a swapped exe passed the second check")
	}
}

// FetchLatest picks the zip's signature asset out of the release by name.
func TestFetchLatestFindsTheSignature(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"tag_name":"v1.2.0","html_url":"https://github.com/o/r/releases/tag/v1.2.0","assets":[
			{"name":"downloadmanagersquared-windows.zip","browser_download_url":"https://github.com/o/r/z","digest":"sha256:ab"},
			{"name":"downloadmanagersquared-windows.zip.sig","browser_download_url":"https://github.com/o/r/z.sig"},
			{"name":"downloadmanagersquared-chromium.zip.sig","browser_download_url":"https://github.com/o/r/c.sig"}]}`)
	}))
	defer srv.Close()
	l, err := FetchLatest(context.Background(), srv.Client(), srv.URL)
	if err != nil || l.SigURL != "https://github.com/o/r/z.sig" || l.ZipURL != "https://github.com/o/r/z" {
		t.Fatalf("%+v, %v", l, err)
	}
}
