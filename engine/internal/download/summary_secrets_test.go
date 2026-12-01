package download

import (
	"encoding/json"
	"strings"
	"testing"
)

// P-XFER-UI: what the downloads list is sent (Summary, drawn by the popup and the Downloads window, and shown in the
// state event) holds no cookie and no login, for a download added with both.
func TestTheSummaryHoldsNoCookieOrLogin(t *testing.T) {
	t.Parallel()
	const cookie, login, linkCookie, linkLogin = "sid=SECRETCOOKIE1", "user:SECRETLOGIN2", "sid=SECRETCOOKIE3", "me:SECRETLOGIN4"
	d := New(&testEnv{finished: make(chan struct{})}, State{
		ID: "s1", URL: "https://example.com/f.bin", Dir: t.TempDir(), Cookie: cookie, Login: login,
		Links: map[string]*Link{"eth": {URL: "https://cdn.example.com/f.bin", Cookie: linkCookie, Login: linkLogin}},
	})
	b, err := json.Marshal(d.Summary())
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"SECRETCOOKIE", "SECRETLOGIN"} {
		if strings.Contains(string(b), secret) {
			t.Fatalf("the summary shows %s:\n%s", secret, b)
		}
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(b, &keys); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"cookie", "login", "password", "referer"} {
		if _, has := keys[k]; has {
			t.Errorf("the summary has a %q field", k)
		}
	}
	var links map[string]map[string]json.RawMessage
	if err := json.Unmarshal(keys["links"], &links); err != nil {
		t.Fatal(err)
	}
	for iface, l := range links {
		for _, k := range []string{"cookie", "login", "url", "referer"} {
			if _, has := l[k]; has {
				t.Errorf("link %s has a %q field", iface, k)
			}
		}
	}
}
