package download

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// With a slow tick, a small download still ends within a fraction of it: the
// probe's answer, the workers and the end are woken, not waited for. Not
// parallel: it changes the tick every download shares.
func TestADownloadDoesNotWaitForTheTickBetweenItsSteps(t *testing.T) {
	old := tickEvery
	tickEvery = 3 * time.Second
	defer func() { tickEvery = old }()
	data := randomData(256 << 10)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "x.bin", time.Time{}, bytes.NewReader(data))
	}))
	defer srv.Close()
	env := &testEnv{ifaces: []Iface{iface("eth", 2, 0)}, main: "eth"}
	start := time.Now()
	d := runToEnd(t, env, State{ID: "w1", URL: srv.URL + "/x.bin", Dir: t.TempDir(), Size: -1})
	if d.Summary().Status != StatusCompleted {
		t.Fatalf("status %s", d.Summary().Status)
	}
	// Probe, worker start and completion each cost one tick (3 s) without the wake.
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("took %v with a %v tick", took, tickEvery)
	}
}
