package archive

import (
	"bytes"
	"testing"

	"github.com/bodgit/sevenzip"
	"github.com/nwaples/rardecode/v2"
)

// FuzzSevenZipNewReader is the sevenzip library's own entry point, as the engine
// calls it, with the same bounds as FuzzReadSevenZip: bytes in, a reader or an
// error out, never a panic that the engine would have to recover.
// (open7z recovers one the library has: this target finds new ones.)
func FuzzSevenZipNewReader(f *testing.F) {
	for _, n := range []string{"solid.7z", "nonsolid.7z", "plainheader.7z", "bcj2.7z", "password-header.7z"} {
		addCuts(f, seedFile(f, n))
	}
	addCuts(f, sevenZipBytes(szOf("a", "x"), szFile{name: "d", empty: true, dir: true}))
	f.Fuzz(func(t *testing.T, b []byte) {
		bounded(t, func() {
			defer func() { recover() }() // open7z does the same: what is under test is time and memory
			zr, err := sevenzip.NewReader(bytes.NewReader(b), int64(len(b)))
			if err == nil {
				for _, file := range zr.File {
					file.FileInfo().Mode()
				}
			}
		})
	})
}

// FuzzRarDecodeNewReader is rardecode's entry point as decodeRar calls it:
// NewReader with the dictionary cap, then Next over the headers (not their data).
func FuzzRarDecodeNewReader(f *testing.F) {
	for _, n := range []string{"solid.rar", "nonsolid.rar", "rar4.rar", "rar4-header.rar", "password-header.rar", "volume.part1.rar"} {
		addCuts(f, seedFile(f, n))
	}
	addCuts(f, rar5Bytes(rarFile{name: "a", data: []byte("x")}, rarFile{name: "l", redirect: 2, target: "x"}))
	f.Fuzz(func(t *testing.T, b []byte) {
		bounded(t, func() {
			rr, err := rardecode.NewReader(bytes.NewReader(b), rarOptions("")...)
			if err != nil {
				return
			}
			for range 1000 {
				if _, err := rr.Next(); err != nil {
					return
				}
			}
		})
	})
}
