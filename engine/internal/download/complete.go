package download

import (
	"cmp"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"

	"downloadmanagersquared/engine/internal/guard"
	"downloadmanagersquared/engine/internal/winutil"
)

// SetHashes sets the checksums the file must have ("" for none). An
// unfinished download checks them when it finishes; a finished one checks its
// file now.
func (d *Download) SetHashes(sha, md string) error {
	// Not while Entries are being freed: what is freed decides whether a hash can apply.
	d.xmu.Lock()
	defer d.xmu.Unlock()
	sha, md = strings.ToLower(strings.TrimSpace(sha)), strings.ToLower(strings.TrimSpace(md))
	if err := checkHex(sha, sha256.Size, "SHA-256"); err != nil {
		return err
	}
	if err := checkHex(md, md5.Size, "MD5"); err != nil {
		return err
	}
	d.mu.Lock()
	if sha == "" && md == "" && !d.st.Version.hashed() && d.needsMirrorCheckLocked() && d.st.Status != StatusCompleted {
		if d.st.Allocated {
			d.mu.Unlock()
			return errUnverifiedMirrors
		}
		d.pinMirrorLocked()
	}
	if f := d.st.Folder; (sha != "" || md != "") && f != nil {
		if f.locked() {
			d.mu.Unlock()
			return errors.New("the archive is being extracted as it downloads, so there won't be a whole file to check")
		}
		if f.On {
			f.On, f.Note = false, hashNote
			d.folderOffLocked()
		}
	}
	d.st.SHA256, d.st.MD5, d.st.HashResult = sha, md, ""
	check := d.st.Status == StatusCompleted && (sha != "" || md != "") && !d.checking
	path := filepath.Join(d.st.Dir, d.st.Filename)
	if check {
		d.checking = true
	}
	d.mu.Unlock()
	d.changed()
	if check {
		go d.checkFinished(path)
	}
	return nil
}

// checkHex: s is empty or n bytes in hex.
func checkHex(s string, n int, name string) error {
	if s == "" {
		return nil
	}
	if b, err := hex.DecodeString(s); err != nil || len(b) != n {
		return fmt.Errorf("a %s checksum is %d hex characters (0-9, a-f)", name, 2*n)
	}
	return nil
}

// checkFinished checks a finished file against the checksums, again if they
// changed meanwhile.
func (d *Download) checkFinished(path string) {
	for {
		d.mu.Lock()
		sha, md := d.st.SHA256, d.st.MD5
		d.mu.Unlock()
		res := "match"
		if sha != "" || md != "" {
			if err := guard.Call("checking the checksum", func() error { return verify(context.Background(), path, sha, md) }); err != nil {
				res = err.Error()
				if !errors.Is(err, errMismatch) {
					res = "could not check the file: " + err.Error()
				}
			}
		}
		d.mu.Lock()
		again := d.st.SHA256 != sha || d.st.MD5 != md
		if !again {
			d.checking = false
			if sha != "" || md != "" {
				d.st.HashResult = res
			}
		}
		d.mu.Unlock()
		d.changed()
		if !again {
			return
		}
	}
}

// hashesLocked: the checksums the file must have, and whether they are the server's.
func (d *Download) hashesLocked() (sha, md string, fromServer bool) {
	sha, md = d.st.SHA256, d.st.MD5
	if sha == "" && md == "" && d.st.Version.hashed() { // a pasted checksum wins
		return d.st.Version.SHA256, d.st.Version.MD5, true
	}
	return sha, md, false
}

func (d *Download) complete(ctx context.Context) error {
	d.xmu.Lock()
	d.mu.Lock()
	f := d.file
	d.file = nil
	sparse := d.st.RangeOK
	sha, md, fromServer := d.hashesLocked()
	part := d.partPath()
	dir, name := d.st.Dir, d.st.Filename
	folder := d.folderOnLocked()
	set := d.set
	// Kept afterwards (ADR 0007): the archive is whole, so it is finished as
	// a normal download is, checked and named, beside its folder.
	keep := folder && d.st.Folder.keepNow(d.keepDefault()) == KeepAfter
	d.mu.Unlock()

	handled, err := func() (bool, error) {
		defer d.xmu.Unlock() // also on a panic, or a checksum or folder action would wait for ever
		return d.completeFolder(f, part, name, folder, keep, fromServer, set)
	}()
	if handled {
		return err
	}
	if f != nil {
		if sparse {
			winutil.SetSparse(f, false)
		}
		// A write Windows still held back can fail only here: the file isn't whole then.
		if err := errors.Join(f.Sync(), f.Close()); err != nil {
			return fmt.Errorf("could not finish writing the file: %w", err)
		}
	}
	for sha != "" || md != "" {
		d.mu.Lock()
		d.st.Status = StatusVerifying
		d.mu.Unlock()
		d.changed()
		if err := verifyFile(ctx, part, sha, md); err != nil {
			switch {
			case errors.Is(err, errMismatch) && fromServer:
				return fmt.Errorf("%s from the server %w: the file arrived damaged, remove the download and add it again", strings.Fields(err.Error())[0], errMismatch)
			case errors.Is(err, errMismatch):
				return fmt.Errorf("%w: remove the download and add it again, or check the value", err)
			}
			return err
		}
		d.mu.Lock()
		nsha, nmd, nfrom := d.hashesLocked()
		if nsha == sha && nmd == md && nfrom == fromServer {
			d.st.HashResult = "match"
			d.mu.Unlock()
			break
		}
		// Changed meanwhile (SetHashes): "match" is for the value that was checked, so check the new one.
		sha, md, fromServer = nsha, nmd, nfrom
		d.mu.Unlock()
	}
	d.markFunc()(part)
	d.mu.Lock()
	replace := d.st.Replace
	d.mu.Unlock()
	final, err := publish(part, dir, name, replace) // replaces a file only when it is the one chosen
	if err != nil {
		return fmt.Errorf("could not rename finished file: %w", err)
	}
	d.mu.Lock()
	d.st.Filename = filepath.Base(final)
	d.mu.Unlock()
	return nil
}

// markFunc writes the Mark of the Web, as a browser would, on a file this
// download produced. A failure (a volume without alternate data streams) is
// only logged: the file is fine without it.
func (d *Download) markFunc() func(path string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.markLocked()
}

func (d *Download) markLocked() func(path string) {
	id, host, ref := d.st.ID, d.st.URL, cmp.Or(d.st.Referer, d.st.PageURL)
	return func(path string) {
		if err := winutil.MarkFromInternet(path, host, ref); err != nil {
			log.Printf("download %s: marking its file as from the internet: %v", id, err)
		}
	}
}

func (d *Download) markExtractedLocked() func(*os.File) {
	id, host, ref := d.st.ID, d.st.URL, cmp.Or(d.st.Referer, d.st.PageURL)
	return func(file *os.File) {
		if err := winutil.MarkOpenFileFromInternet(file, host, ref); err != nil {
			log.Printf("download %s: marking its file as from the internet: %v", id, err)
		}
	}
}

// verifyFile is verify; tests swap it to act while a check runs.
var verifyFile = verify

func verify(ctx context.Context, path, wantSHA, wantMD5 string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	var hs []hash.Hash
	var sh, mh hash.Hash
	if wantSHA != "" {
		sh = sha256.New()
		hs = append(hs, sh)
	}
	if wantMD5 != "" {
		mh = md5.New()
		hs = append(hs, mh)
	}
	if err := hashFile(ctxReader{ctx, f}, hs...); err != nil {
		return err
	}
	if sh != nil && hex.EncodeToString(sh.Sum(nil)) != wantSHA {
		return fmt.Errorf("SHA-256 %w", errMismatch)
	}
	if mh != nil && hex.EncodeToString(mh.Sum(nil)) != wantMD5 {
		return fmt.Errorf("MD5 %w", errMismatch)
	}
	return nil
}

var errMismatch = errors.New("does not match")

var errHashStopped = errors.New("checksum stopped")

// verifyBuf is the read size of a checksum pass. The reader is ctxReader, so
// io.CopyBuffer cannot take os.File's fast path and ignore it.
const verifyBuf = 1 << 20

// hashFile reads r once and gives every chunk to each hash. Each hash runs in
// its own goroutine, so with two hashes both work on a chunk at the same time.
func hashFile(r io.Reader, hs ...hash.Hash) error {
	ws := make([]io.Writer, len(hs))
	pipes := make([]*io.PipeWriter, len(hs))
	errs := make(chan error, len(hs))
	defer func() {
		for _, pw := range pipes {
			if pw != nil {
				pw.CloseWithError(errHashStopped) // a panic in r: the hashes end too (a no-op after the closes below)
			}
		}
	}()
	for i, h := range hs {
		pr, pw := io.Pipe()
		pipes[i], ws[i] = pw, pw
		go func() {
			err := guard.Call("hashing", func() error { _, err := io.CopyBuffer(h, pr, make([]byte, verifyBuf)); return err })
			if err != nil {
				pr.CloseWithError(err) // the writer above must not wait for a reader that left
			}
			errs <- err
		}()
	}
	_, err := io.CopyBuffer(io.MultiWriter(ws...), r, make([]byte, verifyBuf))
	for _, pw := range pipes {
		pw.CloseWithError(err) // ends the hashes; a read error stops them too
	}
	for range hs {
		if e := <-errs; err == nil {
			err = e
		}
	}
	return err
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}
