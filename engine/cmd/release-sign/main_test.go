package main

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"downloadmanagersquared/engine/internal/update"
)

// What -new writes signs a zip with the text the update check verifies; a key
// other than the built-in one, a wrong name or a tag without its v is refused.
func TestMakeKeyThenSign(t *testing.T) {
	dir := t.TempDir()
	pubPath, privPath := filepath.Join(dir, "release.pub"), filepath.Join(dir, "key.txt")
	if err := makeKey(pubPath, privPath); err != nil {
		t.Fatal(err)
	}
	if makeKey(pubPath, privPath) == nil {
		t.Error("-new overwrote an earlier private key file")
	}
	pubB, _ := os.ReadFile(pubPath)
	pub := update.ParseKey(string(pubB))
	keyB, _ := os.ReadFile(privPath)
	key := strings.TrimSpace(string(keyB))
	zip := filepath.Join(dir, update.Zip)
	os.WriteFile(zip, []byte("zip"), 0o644)
	if err := sign(zip, "v1.2.0", key, pub); err != nil {
		t.Fatal(err)
	}
	sigB, _ := os.ReadFile(zip + update.SigSuffix)
	sig, _ := base64.StdEncoding.DecodeString(strings.TrimSpace(string(sigB)))
	sum := sha256.Sum256([]byte("zip"))
	if !ed25519.Verify(pub, update.SignedText("1.2.0", update.Zip, hex.EncodeToString(sum[:])), sig) {
		t.Fatal("the signature does not verify")
	}
	other, _, _ := ed25519.GenerateKey(nil)
	for name, err := range map[string]error{
		"another key":   sign(zip, "v1.2.0", key, other),
		"no key":        sign(zip, "v1.2.0", "", pub),
		"no v":          sign(zip, "1.2.0", key, pub),
		"not a version": sign(zip, "vnext", key, pub),
		"another zip":   sign(filepath.Join(dir, "other.zip"), "v1.2.0", key, pub),
	} {
		if err == nil {
			t.Errorf("%s: signed", name)
		}
	}
}
