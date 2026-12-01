package update

import (
	"context"
	"crypto/ed25519"
	_ "embed"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// releasePub is the release signing key's public half (base64), from a reviewed
// file in this repo, never from the release it checks. The private half is a
// secret of the GitHub release environment (cmd/release-sign).
//
//go:embed release.pub
var releasePub string

// ReleaseKey checks release signatures (nil if release.pub is not a key); tests replace it.
var ReleaseKey = ParseKey(releasePub)

// SigSuffix names the signature asset: the zip's name plus this.
const SigSuffix = ".sig"

// ParseKey decodes a base64 Ed25519 public key; nil when it is not one.
func ParseKey(s string) ed25519.PublicKey {
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil || len(b) != ed25519.PublicKeySize {
		return nil
	}
	return b
}

// SignedText is what a release signature covers: the version and the asset's
// name with its SHA-256 (hex), so a signature can't be replayed onto another
// release or asset.
func SignedText(version, asset, sha256hex string) []byte {
	return fmt.Appendf(nil, "downloadmanagersquared release\nversion %s\nasset %s\nsha256 %s\n", version, asset, strings.ToLower(sha256hex))
}

// CheckSignature fetches l's signature asset and checks it covers l's version
// and the zip's digest, which Download then checks the zip against.
func CheckSignature(ctx context.Context, client *http.Client, l Latest) error {
	refused := func(why string) error {
		return errors.New("the update's signature " + why + ", so it is not installed")
	}
	want, ok := strings.CutPrefix(l.Digest, "sha256:")
	if !ok || len(want) != 64 {
		return errors.New("GitHub gave no checksum for this release, so it is not installed")
	}
	if l.SigURL == "" {
		return refused("is missing")
	}
	if !strings.HasPrefix(l.SigURL, assetPrefix) {
		return refused("is not on GitHub")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, l.SigURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "DMS2-engine")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GitHub answered %s for the update's signature", resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<10))
	if err != nil {
		return err
	}
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(b)))
	if err != nil || len(sig) != ed25519.SignatureSize {
		return refused("is unreadable")
	}
	if len(ReleaseKey) != ed25519.PublicKeySize || !ed25519.Verify(ReleaseKey, SignedText(l.Version, Zip, want), sig) {
		return refused("does not match")
	}
	return nil
}
