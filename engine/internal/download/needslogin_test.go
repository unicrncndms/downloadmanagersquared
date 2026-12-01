package download

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// A link that gets a web page or a 401/403, and whose resolve then fails, stops
// the download paused (not failed) with NeedsLogin set: the popup's logged-in hint reads it.
func TestASiteThatWantsALoginPausesWithNeedsLogin(t *testing.T) {
	t.Parallel()
	for name, answer := range map[string]http.HandlerFunc{
		"web page": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			w.Write([]byte("<html>log in</html>"))
		},
		"403": func(w http.ResponseWriter, r *http.Request) { http.Error(w, "no", http.StatusForbidden) },
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(answer)
			defer srv.Close()
			env := &testEnv{ifaces: []Iface{iface("eth", 2, 0)}, main: "eth"}
			var d *Download
			env.resolve = func(id, ifc, page string) { d.ResolveFailed(ifc, "no download button found") }
			d = New(env, State{ID: "nl", URL: srv.URL + "/file", PageURL: srv.URL + "/page", Dir: t.TempDir(), Size: -1})
			d.Start()
			deadline := time.Now().Add(10 * time.Second)
			for (d.Running() || d.Status() != StatusPaused) && time.Now().Before(deadline) {
				time.Sleep(50 * time.Millisecond)
			}
			if s := d.Summary(); s.Status != StatusPaused || s.Error == "" || !s.NeedsLogin {
				t.Fatalf("status %s (%q), needsLogin %v: want paused with an error and needsLogin", s.Status, s.Error, s.NeedsLogin)
			}
			d.RetryLink("eth")
			if d.Summary().NeedsLogin {
				t.Error("a retried link still says it needs a login")
			}
		})
	}
}
