package engine

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// "Check for updates" asks at once, and a development build says so.
func TestCheckUpdateNow(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"tag_name":"v0.9.0","html_url":"https://github.com/o/r/releases/tag/v0.9.0"}`))
	}))
	defer srv.Close()
	dir := t.TempDir()
	dev := newUpdateState(dir, "dev", srv.URL, srv.Client, func() {})
	if _, err := dev.checkUpdateNow(); err != errDevBuild {
		t.Fatalf("a development build checked: %v", err)
	}
	if err := dev.installUpdate(); err != errDevBuild {
		t.Fatalf("a development build installed: %v", err)
	}
	u := newUpdateState(dir, "0.8.0", srv.URL, srv.Client, func() {})
	if view, err := u.checkUpdateNow(); err != nil || view == nil || view.Version != "0.9.0" {
		t.Fatalf("checkUpdateNow = %+v, %v", view, err)
	}
	current := newUpdateState(dir, "0.9.0", srv.URL, srv.Client, func() {})
	if view, err := current.checkUpdateNow(); err != nil || view != nil {
		t.Fatalf("on the newest: %+v, %v", view, err)
	}
}
