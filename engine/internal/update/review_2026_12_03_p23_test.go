package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// TestReview02DownloadLeavesNoZip: after a successful Download only the
// extracted exe may remain in the staging folder; the full release ZIP is dead weight.
func TestReview02DownloadLeavesNoZip(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMP", tmp)
	t.Setenv("TEMP", tmp)
	good := makeZip(t, "LICENSE", "dms-engine.exe")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(good) }))
	defer srv.Close()
	old := assetPrefix
	assetPrefix = srv.URL
	defer func() { assetPrefix = old }()
	h := sha256.Sum256(good)
	exe, _, err := Download(context.Background(), srv.Client(), srv.URL+"/z", "sha256:"+hex.EncodeToString(h[:]))
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(filepath.Dir(exe)) != filepath.Clean(tmp) {
		t.Fatalf("staging folder %s is not under the test TEMP %s", filepath.Dir(exe), tmp)
	}
	ents, _ := os.ReadDir(filepath.Dir(exe))
	for _, e := range ents {
		if e.Name() != "dms-engine.exe" {
			t.Errorf("staging folder still holds %s after a successful Download", e.Name())
		}
	}
}
