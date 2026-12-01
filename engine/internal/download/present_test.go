package download

import (
	"testing"
	"time"
)

func TestPresentLabelsDownloads(t *testing.T) {
	t.Parallel()
	done := time.Date(2026, 11, 3, 18, 0, 0, 0, time.UTC)
	cases := []struct {
		name        string
		in          Summary
		label, tone string
		note        string
		actions     Actions
		partialFile bool
	}{
		{"running", Summary{Status: StatusRunning, Probed: true, RangeOK: true, Size: 10},
			"Downloading", "", "", Actions{Pause: true, ShowInFolder: true, Remove: true, Rename: true}, true},
		{"not probed yet", Summary{Status: StatusQueued},
			"Queued", "dim", "Waiting in the queue", Actions{Pause: true, Remove: true, Rename: true}, true},
		{"no ranges", Summary{Status: StatusRunning, Probed: true, Size: 10},
			"Downloading", "", "main connection only", Actions{Pause: true, ShowInFolder: true, Remove: true, Rename: true}, true},
		{"paused", Summary{Status: StatusPaused, Probed: true, RangeOK: true},
			"Paused", "dim", "", Actions{Resume: true, ShowInFolder: true, Remove: true, Rename: true}, true},
		{"waiting for the VPN", Summary{Status: StatusPaused, Probed: true, RangeOK: true, WaitVPN: true},
			"Waiting for VPN", "dim", "", Actions{Resume: true, ShowInFolder: true, Remove: true, Rename: true}, true},
		{"waiting for its drive", Summary{Status: StatusPaused, Probed: true, RangeOK: true, WaitDrive: true},
			"Waiting for drive", "dim", "", Actions{Resume: true, ShowInFolder: true, Remove: true, Rename: true}, true},
		{"failed", Summary{Status: StatusFailed, Probed: true, RangeOK: true},
			"Failed", "bad", "", Actions{Resume: true, ShowInFolder: true, Remove: true, Rename: true}, true},
		{"extraction failed, all arrived", Summary{Status: StatusFailed, Probed: true, RangeOK: true, Size: 10, Done: 10,
			Folder: &FolderSummary{On: true, Into: "C:\\x", ExtractFailed: true}},
			"Extraction failed", "bad", "downloaded, not extracted", Actions{Resume: true, ShowInFolder: true, Remove: true}, true},
		{"extraction failed midway", Summary{Status: StatusFailed, Probed: true, RangeOK: true, Size: 10, Done: 4,
			Folder: &FolderSummary{On: true, Into: "C:\\x", ExtractFailed: true}},
			"Extraction failed", "bad", "", Actions{Resume: true, ShowInFolder: true, Remove: true}, true},
		{"completed", Summary{Status: StatusCompleted, Probed: true, RangeOK: true},
			"Completed", "ok", "", Actions{ShowInFolder: true, Remove: true, Open: true, DeleteFile: true}, false},
		{"torrent learning files", Summary{Kind: KindTorrent, Status: StatusMetadata},
			"Finding files", "", "Asking peers for the torrent's files…", Actions{Pause: true, Remove: true}, true},
		{"torrent choosing before files", Summary{Kind: KindTorrent, Status: StatusChoosing},
			"Waiting for you", "", "Not in the swarm yet: finding the files needs peers", Actions{Cancel: true}, true},
		{"torrent choosing files", Summary{Kind: KindTorrent, Status: StatusChoosing, Size: 10, Files: []FileSummary{{Size: 10}}},
			"Waiting for you", "", "", Actions{Cancel: true}, true},
		{"torrent seeding", Summary{Kind: KindTorrent, Status: StatusSeeding, Size: 10, Done: 10, Finished: done},
			"Seeding", "ok", "complete", Actions{Pause: true, ShowInFolder: true, Remove: true, Open: true}, false},
		{"torrent done seeding", Summary{Kind: KindTorrent, Status: StatusCompleted, Size: 10, Done: 10, Finished: done},
			"Finished", "ok", "complete", Actions{ShowInFolder: true, Remove: true, Open: true, DeleteFile: true}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := Present(c.in)
			if s.Label != c.label || s.Tone != c.tone || s.Note != c.note {
				t.Errorf("got label %q tone %q note %q, want %q %q %q", s.Label, s.Tone, s.Note, c.label, c.tone, c.note)
			}
			if s.Actions != c.actions {
				t.Errorf("actions %+v, want %+v", s.Actions, c.actions)
			}
			if s.PartialFile != c.partialFile {
				t.Errorf("partialFile %v, want %v", s.PartialFile, c.partialFile)
			}
		})
	}
}

func TestPresentLabelsLinks(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name        string
		kind        string
		status      Status
		link        LinkSummary
		label, tone string
		canRetry    bool
	}{
		{"fetching", "", StatusRunning, LinkSummary{Status: LinkReady, Conns: 4}, "Downloading", "ok", false},
		{"ready but idle", "", StatusPaused, LinkSummary{Status: LinkReady}, "Ready", "ok", false},
		{"backing off", "", StatusRunning, LinkSummary{Status: LinkReady, Conns: 2, busy: true, allowed: 2, maxConns: 4},
			"Server busy · 2 of 4 requests", "warn", false},
		{"backing off while retrying", "", StatusRunning, LinkSummary{Status: LinkRetrying, busy: true, allowed: 0, maxConns: 4},
			"Server busy · 0 of 4 requests", "warn", true},
		{"retrying", "", StatusRunning, LinkSummary{Status: LinkRetrying}, "Retrying soon", "warn", true},
		{"failed", "", StatusRunning, LinkSummary{Status: LinkFailed}, "Failed", "bad", true},
		{"mismatch", "", StatusRunning, LinkSummary{Status: LinkMismatch}, "Different file: excluded", "bad", true},
		{"needs landing page", "", StatusRunning, LinkSummary{Status: LinkNeedsPage}, "Needs landing page", "warn", false},
		{"resolving", "", StatusRunning, LinkSummary{Status: LinkResolving}, "Getting link in browser", "warn", false},
		{"probing", "", StatusRunning, LinkSummary{Status: LinkProbing}, "Checking link", "", false},
		{"torrent downloading", KindTorrent, StatusRunning, LinkSummary{Status: LinkReady, Conns: 3}, "Downloading", "ok", false},
		{"torrent seeding", KindTorrent, StatusSeeding, LinkSummary{Status: LinkReady, Conns: 3}, "Seeding", "ok", false},
		{"torrent checking", KindTorrent, StatusChecking, LinkSummary{Status: LinkReady, Conns: 3}, "Connected", "ok", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := Present(Summary{Kind: c.kind, Status: c.status, Links: map[string]LinkSummary{"eth": c.link}})
			l := s.Links["eth"]
			if l.Label != c.label || l.Tone != c.tone || l.CanRetry != c.canRetry {
				t.Errorf("got %q %q retry %v, want %q %q retry %v", l.Label, l.Tone, l.CanRetry, c.label, c.tone, c.canRetry)
			}
		})
	}
}

func TestPresentSection(t *testing.T) {
	t.Parallel()
	retry := map[string]LinkSummary{"eth": {Status: LinkFailed}}
	on := func(f FolderSummary) *FolderSummary { f.On = true; return &f }
	cases := []struct {
		name string
		in   Summary
		want string
	}{
		{"running", Summary{Status: StatusRunning}, SectionActive},
		{"verifying", Summary{Status: StatusVerifying}, SectionActive},
		{"finding files", Summary{Kind: KindTorrent, Status: StatusMetadata}, SectionActive},
		{"checking files", Summary{Kind: KindTorrent, Status: StatusChecking}, SectionActive},
		{"seeding", Summary{Kind: KindTorrent, Status: StatusSeeding}, SectionSeeding},
		{"queued", Summary{Status: StatusQueued}, SectionQueued},
		{"paused", Summary{Status: StatusPaused}, SectionPaused},
		{"paused with an error", Summary{Status: StatusPaused, Error: "disk full"}, SectionNeeds},
		{"paused for the VPN", Summary{Status: StatusPaused, Error: "no tunnel", WaitVPN: true}, SectionPaused},
		{"torrent paused for the VPN", Summary{Kind: KindTorrent, Status: StatusPaused, Error: "no tunnel", WaitVPN: true}, SectionPaused},
		{"failed", Summary{Status: StatusFailed}, SectionNeeds},
		{"torrent choosing", Summary{Kind: KindTorrent, Status: StatusChoosing}, SectionNeeds},
		{"link to retry", Summary{Status: StatusRunning, Links: retry}, SectionNeeds},
		{"completed", Summary{Status: StatusCompleted}, SectionDone},
		{"torrent done seeding", Summary{Kind: KindTorrent, Status: StatusCompleted}, SectionDone},
		{"folder without a folder chosen", Summary{Status: StatusRunning, Folder: on(FolderSummary{})}, SectionNeeds},
		{"folder chosen", Summary{Status: StatusRunning, Folder: on(FolderSummary{Into: "x"})}, SectionActive},
		{"folder off", Summary{Status: StatusRunning, Folder: &FolderSummary{}}, SectionActive},
		{"torrent ignores the folder", Summary{Kind: KindTorrent, Status: StatusRunning, Folder: on(FolderSummary{})}, SectionActive},
		{"completed folder without a folder chosen", Summary{Status: StatusCompleted, Folder: on(FolderSummary{})}, SectionDone},
		{"archive password wanted", Summary{Status: StatusRunning, Folder: on(FolderSummary{Into: "x", Ask: AskPassword})}, SectionNeeds},
		{"password wanted by a fetched part", Summary{Status: StatusCompleted, Folder: on(FolderSummary{Into: "x", Ask: AskWrong, Set: &SetSummary{}})}, SectionNeeds},
		{"password wanted by a finished download", Summary{Status: StatusCompleted, Folder: on(FolderSummary{Into: "x", Ask: AskWrong})}, SectionDone},
		{"a part missing", Summary{Status: StatusRunning, Folder: on(FolderSummary{Into: "x", Set: &SetSummary{Missing: []int{2}}})}, SectionNeeds},
		{"a fetched part whose set's extraction fails", Summary{Status: StatusCompleted, Folder: on(FolderSummary{Into: "x", Set: &SetSummary{Failing: true, Note: "Extraction failed, trying again: x"}})}, SectionNeeds},
		{"a part fetched while its set extracts", Summary{Status: StatusCompleted, Folder: on(FolderSummary{Into: "x", Set: &SetSummary{}})}, SectionActive},
		{"a part of an extracted set", Summary{Status: StatusCompleted, Folder: on(FolderSummary{Into: "x", Set: &SetSummary{Finished: true}})}, SectionDone},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Present(c.in).Section; got != c.want {
				t.Errorf("section %q, want %q", got, c.want)
			}
		})
	}
}

// A label that only restates the status is plain, so the row leaves it off;
// one that says more (Moving…, Failed, a checksum mismatch) is not.
func TestPresentPlain(t *testing.T) {
	t.Parallel()
	moving := &FolderSummary{On: true, Into: "x", MovingNow: true}
	cases := []struct {
		name string
		in   Summary
		want bool
	}{
		{"downloading", Summary{Status: StatusRunning}, true},
		{"queued", Summary{Status: StatusQueued}, true},
		{"paused", Summary{Status: StatusPaused}, true},
		{"seeding", Summary{Kind: KindTorrent, Status: StatusSeeding}, true},
		{"moving", Summary{Status: StatusRunning, Folder: moving}, false},
		{"failed", Summary{Status: StatusFailed}, false},
		{"completed", Summary{Status: StatusCompleted}, false},
	}
	for _, c := range cases {
		if got := Present(c.in).Plain; got != c.want {
			t.Errorf("%s: plain %v, want %v", c.name, got, c.want)
		}
	}
}

func TestPresentOffersAgainOnlyOnAFinishedHTTPDownload(t *testing.T) {
	t.Parallel()
	done := Summary{Status: StatusCompleted, Probed: true, URL: "https://x.test/f"}
	if a := Present(done).Actions; !a.Again || !a.Open || !a.DeleteFile {
		t.Errorf("finished: %+v, want open, deleteFile and again", a)
	}
	for name, s := range map[string]Summary{
		"running": {Status: StatusRunning, Probed: true, URL: "https://x.test/f"},
		"failed":  {Status: StatusFailed, Probed: true, URL: "https://x.test/f"},
		"torrent": {Kind: KindTorrent, Status: StatusCompleted, Size: 1, URL: "magnet:?x"},
	} {
		a := Present(s).Actions
		if a.Again || (name != "torrent" && (a.Open || a.DeleteFile)) {
			t.Errorf("%s: %+v offers more than it should", name, a)
		}
	}
}

// A download whose every link is retrying or failed says why on its row, not
// "Checking the link…"; one link still working keeps the row as it was.
func TestPresentEveryLinkDown(t *testing.T) {
	t.Parallel()
	dns := "The server's name x.invalid can't be found: check the link, or this connection's DNS"
	cases := []struct {
		name        string
		links       map[string]LinkSummary
		label, note string
	}{
		{"one error", map[string]LinkSummary{"eth": {Status: LinkRetrying, Error: dns}, "wifi": {Status: LinkFailed, Error: dns}}, "Retrying", dns},
		{"different errors", map[string]LinkSummary{"eth": {Status: LinkRetrying, Error: dns}, "wifi": {Status: LinkRetrying, Error: "HTTP 500"}},
			"Retrying", "No connection can reach the link yet: see Details"},
		{"checking again after the error", map[string]LinkSummary{"eth": {Status: LinkProbing, Error: dns}}, "Retrying", dns},
		{"one still checking", map[string]LinkSummary{"eth": {Status: LinkRetrying, Error: dns}, "wifi": {Status: LinkProbing}}, "Downloading", "Checking the link…"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := Present(Summary{Status: StatusRunning, Size: -1, Links: c.links})
			if s.Label != c.label || s.Note != c.note {
				t.Errorf("got %q / %q, want %q / %q", s.Label, s.Note, c.label, c.note)
			}
			if c.label == "Retrying" && (s.Tone != "warn" || s.Plain || s.Section != SectionNeeds) {
				t.Errorf("tone %q plain %v section %q", s.Tone, s.Plain, s.Section)
			}
		})
	}
}

// Only a server that pushed back makes a link busy; an error being retried does not.
func TestPresentBusyOnlyWhenTheServerPushedBack(t *testing.T) {
	t.Parallel()
	s := Present(Summary{Status: StatusRunning, Links: map[string]LinkSummary{
		"a": {Status: LinkRetrying, Error: "no such host"},
		"b": {Status: LinkRetrying, busy: true, maxConns: 4},
	}})
	if s.Links["a"].Busy || !s.Links["b"].Busy {
		t.Errorf("busy a=%v b=%v, want false true", s.Links["a"].Busy, s.Links["b"].Busy)
	}
}
