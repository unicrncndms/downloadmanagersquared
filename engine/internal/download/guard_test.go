package download

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// panicTransport answers the probe, then panics on the first chunk request:
// a bug in a download connection.
type panicTransport struct{}

func (panicTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Header.Get("Range") != "bytes=0-0" {
		panic("a bug in a download connection")
	}
	return http.DefaultTransport.RoundTrip(r)
}

// A panic in one download's connection fails that download with an internal
// error; the process, and so every other download, lives on.
func TestAPanicInADownloadConnectionFailsOnlyThatDownload(t *testing.T) {
	t.Parallel()
	data := randomData(1 << 20)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "f.bin", time.Time{}, strings.NewReader(string(data)))
	}))
	defer srv.Close()
	env := &testEnv{ifaces: []Iface{{ID: "eth", Conns: 2, Client: &http.Client{Transport: panicTransport{}}}}, main: "eth", finished: make(chan struct{})}
	d := New(env, State{ID: "p1", URL: srv.URL + "/f.bin", Dir: t.TempDir(), Size: -1, Status: StatusQueued})
	d.Start()
	select {
	case <-env.finished:
	case <-time.After(30 * time.Second):
		t.Fatalf("timeout: %+v", d.Summary())
	}
	if s := d.Summary(); s.Status != StatusFailed || !strings.Contains(s.Error, "internal error") {
		t.Errorf("status %s, error %q: want failed with an internal error", s.Status, s.Error)
	}
}
