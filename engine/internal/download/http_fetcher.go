// This file probes and reads HTTP links, including range validation and sweeps.
package download

import (
	"context"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"downloadmanagersquared/engine/internal/netif"
)

type httpFetcher struct {
	d           *Download
	probeClient *http.Client
	client      *http.Client
	link        Link
}

func (f *httpFetcher) policy() fetchPolicy {
	return fetchPolicy{sweep: true, checkWholeEnd: checkWholeBodyEnd}
}

func (f *httpFetcher) close() {}

func newRequest(ctx context.Context, l Link, ua string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(netif.WithGuard(ctx, l.Guard), http.MethodGet, l.URL, nil)
	if err != nil {
		return nil, err
	}
	SetLogin(req, l.Login)
	if l.Cookie != "" {
		req.Header.Set("Cookie", string(l.Cookie))
	}
	if l.Referer != "" {
		req.Header.Set("Referer", l.Referer)
	}
	if ua != "" {
		req.Header.Set("User-Agent", ua)
	}
	req.Header.Set("Accept-Encoding", "identity")
	return req, nil
}

// probe asks for the first byte only: enough to learn size, range support and name.
func (f *httpFetcher) probe(ctx context.Context) (probeResult, error) {
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	req, err := newRequest(ctx, f.link, f.d.st.UserAgent)
	if err != nil {
		return probeResult{}, err
	}
	req.Header.Set("Range", "bytes=0-0")
	var family string // of the last connection, the one the answer came over
	req = req.WithContext(httptrace.WithClientTrace(req.Context(), &httptrace.ClientTrace{GotConn: func(i httptrace.GotConnInfo) {
		family = "IPv6"
		if a, ok := i.Conn.RemoteAddr().(*net.TCPAddr); !ok || a.IP.To4() != nil {
			family = "IPv4"
		}
	}}))
	resp, err := f.probeClient.Do(req)
	if err != nil {
		return probeResult{}, err
	}
	defer func() {
		// Read to the end here, the connection is back in the pool before the
		// first worker asks; Close alone drains in the background, too late.
		// Never for a whole-file 200 body: that is the download.
		if resp.StatusCode == http.StatusPartialContent || (resp.ContentLength >= 0 && resp.ContentLength <= 4096) {
			io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		}
		resp.Body.Close()
	}()

	r := probeResult{status: resp.StatusCode, size: -1, family: family}
	// The hop is followed (netif's CheckRedirect); the card says it happened.
	r.plain = req.URL.Scheme == "https" && resp.Request.URL.Scheme == "http"
	r.isPage = isPageAnswer(resp.Header)
	switch resp.StatusCode {
	case http.StatusPartialContent:
		if _, total, ok := parseContentRange(resp.Header.Get("Content-Range")); ok && total >= 0 {
			r.size, r.rangeOK = total, true
		}
	case http.StatusOK:
		r.size = resp.ContentLength
	}
	if r.status == http.StatusOK || r.status == http.StatusPartialContent {
		r.version = versionOf(resp.Header)
		r.dups = duplicates(resp.Header.Values("Link"), resp.Request.URL)
	}
	r.name = remoteName(resp)
	if r.busy() {
		r.wait = retryAfter(resp.Header.Get("Retry-After"), time.Now())
	}
	return r, nil
}

// pageAnswer ends each link error for "got a web page", loginAnswer each one
// for an HTTP 401 or 403: the summary's NeedsLogin looks for them.
const (
	pageAnswer  = "a web page, not the file"
	loginAnswer = "the site may want a login"
)

// asksLogin: a link error that says the site may want a login.
func asksLogin(msg string) bool {
	return strings.Contains(msg, pageAnswer) || strings.Contains(msg, loginAnswer)
}

// withLogin adds loginAnswer to msg for a 401 or 403.
func withLogin(msg string, status int) string {
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return msg + "; " + loginAnswer
	}
	return msg
}

// isPageAnswer: the answer is a web page, not the file. An attached .html is the file.
func isPageAnswer(h http.Header) bool {
	ct, _, _ := mime.ParseMediaType(h.Get("Content-Type"))
	disp, _, _ := mime.ParseMediaType(h.Get("Content-Disposition"))
	return (ct == "text/html" || ct == "application/xhtml+xml") && disp != "attachment"
}

// parseContentRange reads "bytes START-END/TOTAL"; total is -1 for "*".
func parseContentRange(s string) (start, total int64, ok bool) {
	s, found := strings.CutPrefix(strings.TrimSpace(s), "bytes ")
	if !found {
		return 0, 0, false
	}
	rng, tot, found := strings.Cut(s, "/")
	if !found {
		return 0, 0, false
	}
	first, _, found := strings.Cut(rng, "-")
	if !found {
		return 0, 0, false
	}
	start, err := strconv.ParseInt(first, 10, 64)
	if err != nil {
		return 0, 0, false
	}
	if tot == "*" {
		return start, -1, true
	}
	total, err = strconv.ParseInt(tot, 10, 64)
	return start, total, err == nil && total >= 0
}

func remoteName(resp *http.Response) string {
	if _, params, err := mime.ParseMediaType(resp.Header.Get("Content-Disposition")); err == nil && params["filename"] != "" {
		return SanitizeFilename(params["filename"])
	}
	if resp.Request != nil && resp.Request.URL != nil {
		base := path.Base(resp.Request.URL.Path)
		if u, err := url.PathUnescape(base); err == nil {
			base = u
		}
		if base != "/" && base != "." {
			return SanitizeFilename(base)
		}
	}
	return ""
}

func statusError(resp *http.Response) *fetchError {
	if linkRejected(resp.StatusCode) {
		return &fetchError{kind: kindExpired, msg: withLogin("link rejected: "+resp.Status, resp.StatusCode)}
	}
	if serverBusy(resp.StatusCode) {
		return &fetchError{kind: kindBusy, msg: "server busy: " + resp.Status, retryAfter: retryAfter(resp.Header.Get("Retry-After"), time.Now())}
	}
	if resp.StatusCode >= 400 {
		return &fetchError{kind: kindHTTP, msg: fmt.Sprintf("HTTP %s", resp.Status)}
	}
	return nil
}

// open sends the range request for a chunk and checks the answer is the
// right part of the right file; the body is what to read. A sweep asks for the
// whole file instead, so its body starts at byte 0.
func (f *httpFetcher) open(_, rctx context.Context, chunk chunkRequest) (io.ReadCloser, error) {
	start, end, size := chunk.start, chunk.end, chunk.size
	ranged, sweep, ver := chunk.ranged, chunk.sweep, chunk.version
	req, err := newRequest(rctx, f.link, f.d.st.UserAgent)
	if err != nil {
		return nil, &fetchError{kind: kindRange, msg: err.Error()}
	}
	if ranged && !sweep {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end-1))
	}
	resp, err := f.client.Do(req)
	if err != nil {
		return nil, err
	}
	if ranged {
		// Before anything else: data from another version must never reach the file.
		if fe := changedError(resp, size, ver); fe != nil {
			resp.Body.Close()
			return nil, fe
		}
	}
	if fe := statusError(resp); fe != nil {
		resp.Body.Close()
		return nil, fe
	}
	// The probe got the file, so a page now is a link that has stopped working
	// (an error page sent with 200): never write it into the file.
	if isPageAnswer(resp.Header) {
		resp.Body.Close()
		return nil, &fetchError{kind: kindExpired, msg: "link now leads to " + pageAnswer}
	}
	if sweep || !ranged {
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			return nil, &fetchError{kind: kindRange, msg: "server sent part of the file when asked for all of it (" + resp.Status + ")"}
		}
		if size >= 0 && resp.ContentLength >= 0 && resp.ContentLength != size {
			resp.Body.Close()
			return nil, &fetchError{kind: kindChanged, msg: versionMsg}
		}
	} else {
		if resp.StatusCode != http.StatusPartialContent {
			resp.Body.Close()
			return nil, &fetchError{kind: kindRange, msg: "server ignored the range request (" + resp.Status + ")"}
		}
		if cs, _, ok := parseContentRange(resp.Header.Get("Content-Range")); !ok || cs != start {
			resp.Body.Close()
			return nil, &fetchError{kind: kindRange, msg: "server sent the wrong part of the file"}
		}
	}
	if req.URL.Scheme == "https" && resp.Request.URL.Scheme == "http" {
		f.d.markPlain(f.link.URL) // the probe may have stayed on https
	}
	return resp.Body, nil
}

// checkWholeBodyEnd checks the end of the body before committing the last bytes
// to the plan. A response without a Content-Length can still be too long.
func checkWholeBodyEnd(r io.Reader) error {
	var extra [1]byte
	if _, err := io.ReadFull(r, extra[:]); err != io.EOF {
		if err != nil {
			return err
		}
		return &fetchError{kind: kindChanged, msg: versionMsg}
	}
	return nil
}

// SetLogin sends login, as SplitLogin gives it, as Basic auth; nothing when it is empty.
func SetLogin(req *http.Request, login Secret) {
	if login != "" {
		req.SetBasicAuth(ftpLogin(string(login)))
	}
}
