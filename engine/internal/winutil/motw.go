package winutil

import (
	"net/url"
	"os"
	"strings"

	"github.com/Microsoft/go-winio"
)

// MarkFromInternet writes the Mark of the Web a browser writes on a download:
// a Zone.Identifier stream with ZoneId=3 (Internet), so SmartScreen, Office
// Protected View and archive tools treat the file as from the internet.
// hostURL and referrer may be "". A volume without alternate data streams
// (FAT32, exFAT) returns an error the caller only logs.
func MarkFromInternet(path, hostURL, referrer string) error {
	// A read-only file takes no new stream; it stays read-only after.
	if fi, err := os.Stat(path); err == nil && fi.Mode().Perm()&0o200 == 0 {
		if err := os.Chmod(path, 0o666); err == nil {
			defer os.Chmod(path, fi.Mode().Perm())
		}
	}
	return os.WriteFile(path+":Zone.Identifier", []byte(internetMark(hostURL, referrer)), 0o666)
}

// MarkOpenFileFromInternet writes the mark through the file's existing handle.
// The file must have been opened for synchronous writes.
func MarkOpenFileFromInternet(file *os.File, hostURL, referrer string) error {
	mark := internetMark(hostURL, referrer)
	backup := winio.NewBackupFileWriter(file, false)
	defer backup.Close()
	stream := winio.NewBackupStreamWriter(backup)
	if err := stream.WriteHeader(&winio.BackupHeader{
		Id: winio.BackupAlternateData, Size: int64(len(mark)), Name: ":Zone.Identifier:$DATA",
	}); err != nil {
		return err
	}
	_, err := stream.Write([]byte(mark))
	return err
}

func internetMark(hostURL, referrer string) string {
	var b strings.Builder
	b.WriteString("[ZoneTransfer]\r\nZoneId=3\r\n")
	if r := markURL(referrer); r != "" {
		b.WriteString("ReferrerUrl=" + r + "\r\n")
	}
	if h := markURL(hostURL); h != "" {
		b.WriteString("HostUrl=" + h + "\r\n")
	}
	return b.String()
}

// markURL is u as a mark records it: http(s) only, without a user name or
// password, "" for anything else.
func markURL(u string) string {
	p, err := url.Parse(u)
	if err != nil || (p.Scheme != "http" && p.Scheme != "https") {
		return ""
	}
	p.User = nil
	return p.String()
}
