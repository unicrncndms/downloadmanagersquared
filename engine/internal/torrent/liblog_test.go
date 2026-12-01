package torrent

import (
	"bytes"
	"log"
	"log/slog"
	"strings"
	"testing"
)

// The library's warnings reach the log with the library's name; below the
// level and the DHT's repeated bootstrap error don't.
func TestLibraryWarningsReachTheLog(t *testing.T) {
	// not parallel: it swaps the log package's output
	var buf bytes.Buffer
	old, flags := log.Writer(), log.Flags()
	log.SetOutput(&buf)
	log.SetFlags(0)
	t.Cleanup(func() { log.SetOutput(old); log.SetFlags(flags) })
	l := libLog("torrent storage", slog.LevelWarn)
	l.Info("chatter")
	l.Warn("error flushing file before promotion", "file", "x.part")
	l.Error("error bootstrapping during bucket refresh")
	got := buf.String()
	if !strings.Contains(got, `msg="error flushing file before promotion" lib="torrent storage" file=x.part`) || strings.Contains(got, "chatter") || strings.Contains(got, "bootstrapping") || strings.Contains(got, "time=") {
		t.Fatalf("logged %q", got)
	}
}
