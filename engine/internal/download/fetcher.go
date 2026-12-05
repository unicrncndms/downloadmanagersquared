// This file selects the fetcher for a link and defines its probe and chunk contract.
package download

import (
	"context"
	"io"
	"strings"
)

type LinkScheme uint8

const (
	SchemeHTTP LinkScheme = iota
	SchemeFTP
	SchemeSFTP
)

// SchemeOf recognizes FTP (including FTPS) and SFTP, case insensitively.
// Other links follow the HTTP path. Callers admitting new links validate them separately.
func SchemeOf(raw string) LinkScheme {
	u := strings.ToLower(raw)
	switch {
	case strings.HasPrefix(u, "ftp://"), strings.HasPrefix(u, "ftps://"):
		return SchemeFTP
	case strings.HasPrefix(u, "sftp://"):
		return SchemeSFTP
	default:
		return SchemeHTTP
	}
}

type linkFetcher interface {
	probe(context.Context) (probeResult, error)
	open(workerCtx, chunkCtx context.Context, chunk chunkRequest) (io.ReadCloser, error)
	close()
	policy() fetchPolicy
}

type fetchPolicy struct {
	sweep         bool                  // a whole-file request can pass through several chunks
	checkWholeEnd func(io.Reader) error // optional check that the body ends at its known size
}

type chunkRequest struct {
	start, end, size int64
	ranged, sweep    bool
	version          Version
	login            string
}

func fetcherFor(d *Download, ifc Iface, l Link) linkFetcher {
	switch SchemeOf(l.URL) {
	case SchemeFTP:
		return &ftpFetcher{d: d, dial: ifc.Dial, link: l}
	case SchemeSFTP:
		return &sftpFetcher{d: d, dial: ifc.Dial, link: l}
	default:
		return &httpFetcher{d: d, probeClient: ifc.Client, client: ifc.clientFor(l), link: l}
	}
}
