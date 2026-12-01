// Command release-sign makes the release signing key and signs a release's
// engine zip with it, so engines built with the key's public half refuse an
// update a hijacked release serves (decision 11, internal/update/signature.go).
//
//	release-sign -new -private <file>   once: writes internal/update/release.pub and the private key to <file>
//	release-sign -zip <zip> -version vX.Y.Z   in the release job: writes <zip>.sig, key from RELEASE_SIGNING_KEY
//
// Signing refuses a key whose public half is not the one built into this
// engine source, so a wrong secret fails the release instead of shipping
// signatures no engine accepts.
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"downloadmanagersquared/engine/internal/update"
)

func main() {
	newKey := flag.Bool("new", false, "make a new key pair")
	private := flag.String("private", "", "with -new: the file the private key is written to (put it in the release environment's secret, then delete it)")
	pub := flag.String("pub", filepath.Join("internal", "update", "release.pub"), "with -new: the public key file built into the engine")
	zip := flag.String("zip", "", "the zip to sign")
	version := flag.String("version", "", "the release's tag, vX.Y.Z")
	flag.Parse()
	var err error
	if *newKey {
		err = makeKey(*pub, *private)
	} else {
		err = sign(*zip, *version, os.Getenv("RELEASE_SIGNING_KEY"), update.ReleaseKey)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "release-sign:", err)
		os.Exit(1)
	}
}

func makeKey(pubPath, privPath string) error {
	if privPath == "" {
		return errors.New("-private is required")
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	// O_EXCL: never overwrite an earlier private key file.
	f, err := os.OpenFile(privPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.WriteString(f, base64.StdEncoding.EncodeToString(priv.Seed())+"\n")
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if err := os.WriteFile(pubPath, []byte(base64.StdEncoding.EncodeToString(pub)+"\n"), 0o644); err != nil {
		return err
	}
	fmt.Printf("public key written to %s, private key to %s\n", pubPath, privPath)
	return nil
}

// sign writes zip+".sig": the base64 signature of update.SignedText for the
// zip's SHA-256, by the seed in key (base64), which must match want.
func sign(zip, tag, key string, want ed25519.PublicKey) error {
	version := strings.TrimPrefix(tag, "v")
	if filepath.Base(zip) != update.Zip || !strings.HasPrefix(tag, "v") || !update.Release(version) {
		return fmt.Errorf("-zip <dir>/%s and -version vX.Y.Z are required", update.Zip)
	}
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(key))
	if err != nil || len(seed) != ed25519.SeedSize {
		return errors.New("RELEASE_SIGNING_KEY is missing or not a key")
	}
	priv := ed25519.NewKeyFromSeed(seed)
	if !priv.Public().(ed25519.PublicKey).Equal(want) {
		return errors.New("RELEASE_SIGNING_KEY is not the key whose public half is in internal/update/release.pub")
	}
	b, err := os.ReadFile(zip)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(b)
	msg := update.SignedText(version, update.Zip, hex.EncodeToString(sum[:]))
	sig := base64.StdEncoding.EncodeToString(ed25519.Sign(priv, msg))
	return os.WriteFile(zip+update.SigSuffix, []byte(sig+"\n"), 0o644)
}
