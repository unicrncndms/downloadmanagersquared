package main

import (
	"path/filepath"
	"testing"
)

func TestOpenRequestAcceptsOneTorrentOrMagnet(t *testing.T) {
	file := filepath.Join(t.TempDir(), "two words.TORRENT")
	for _, args := range [][]string{{file}, {"--open", file}} {
		got, err := openRequest(args)
		if err != nil || got.FilePath != file || got.URL != "" || got.Dir != "" {
			t.Fatalf("file request: %+v, %v", got, err)
		}
	}
	const magnet = "magnet:?xt=urn:btih:0000000000000000000000000000000000000005&dn=two%20words"
	got, err := openRequest([]string{"MAGNET:" + magnet[len("magnet:"):]})
	if err != nil || got.URL != magnet || got.FilePath != "" || got.Dir != "" {
		t.Fatalf("magnet request: %+v, %v", got, err)
	}
}

func TestOpenRequestRejectsExtraArgumentsAndNonTorrentPaths(t *testing.T) {
	for _, args := range [][]string{
		{}, {"--open"}, {"--open", "--uninstall"}, {"--open", "magnet:?xt=bad", "--uninstall"},
		{"magnet:?xt=bad", "--updated"}, {"https://example.com/file.torrent"}, {"file.meta4"},
		{`\\server\share\file.torrent`}, {`\\?\C:\file.torrent`}, {`C:\NUL\file.torrent`},
		{`C:\folder\file:alternate.torrent`}, {`magnet:?dn="quoted"`},
	} {
		if _, err := openRequest(args); err == nil {
			t.Errorf("accepted %q", args)
		}
	}
}
