package download

import "testing"

// A Download as folder whose bytes are all in and that waits for its extract
// folder says so, instead of "Downloading".
func TestAFinishedFolderDownloadSaysItWaitsForItsExtractFolder(t *testing.T) {
	t.Parallel()
	s := Present(Summary{Status: StatusRunning, Size: 100, Done: 100, Folder: &FolderSummary{On: true}})
	if s.Label != "Finished: waiting for extract location" {
		t.Errorf("label %q", s.Label)
	}
	if s := Present(Summary{Status: StatusRunning, Size: 100, Done: 40, Folder: &FolderSummary{On: true}}); s.Label != "Downloading" {
		t.Errorf("half done: label %q", s.Label)
	}
}
