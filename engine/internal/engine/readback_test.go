package engine

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"downloadmanagersquared/engine/internal/ipc"
)

// No read method gives back a secret a download was added with: a cookie, a login in the link, a referer token.
// (A PIA login and tunnel keys are kept by the vpn package and have no read method; Settings has no field for them.)
func TestNoReadMethodReturnsASecret(t *testing.T) {
	t.Parallel()
	e := openTemp(t)
	const cookie, pass = "COOKIESENTINEL", "PASSSENTINEL"
	id, err := e.Add(AddRequest{URL: "https://bob:" + pass + "@example.com/a.iso", Cookie: "sid=" + cookie})
	if err != nil {
		t.Fatal(err)
	}
	x := connectExtension(t, e, fakeBrowserExe(t, "firefox.exe"), "UA")
	idp := fmt.Sprintf(`{"id":%q}`, id)
	reads := map[string]string{"getState": "", "getSettings": "", "hello": `{}`, "downloadLog": idp, "diagnostics": idp,
		"torrentFiles": idp, "recipes": "", "sftpLogins": "", "sftpHostKeys": "", "extensionBrowsers": "", "version": ""}
	for m, p := range reads {
		res, err := e.Call(x.conn, m, []byte(p))
		if err != nil {
			t.Errorf("%s: %v", m, err)
			continue
		}
		if after, ok := res.(ipc.AfterReply); ok {
			res = after.Result
		}
		b, _ := json.Marshal(res)
		if s := string(b); strings.Contains(s, cookie) || strings.Contains(s, pass) {
			t.Errorf("%s returns a secret: %.200s", m, s)
		}
	}
	b, _ := json.Marshal(summaryOf(t, e, id))
	if s := string(b); strings.Contains(s, cookie) || strings.Contains(s, pass) {
		t.Errorf("Summary returns a secret: %.200s", s)
	}
}
