package download

import (
	"fmt"
	"path/filepath"
	"strings"
)

// KindTorrent is a torrent's Summary.Kind; an HTTP download's is empty.
const KindTorrent = "torrent"

// Actions are the buttons a download offers.
type Actions struct {
	Pause        bool `json:"pause"`
	Resume       bool `json:"resume"`
	ShowInFolder bool `json:"showInFolder"`
	Remove       bool `json:"remove"`
	Open         bool `json:"open"`       // the finished file opens in its default app
	DeleteFile   bool `json:"deleteFile"` // the finished file goes to the Recycle Bin
	Again        bool `json:"again"`      // a new download from the same link
	Cancel       bool `json:"cancel"`     // a torrent waiting for its files to be chosen: Remove under another name
	Rename       bool `json:"rename"`     // the unfinished file's name can be changed (Summary.RenameNote says why not)
	// Record the landing page's recipe now, while someone is there. Set by the
	// engine, which knows the browsers' recipes, not by Present.
	RecordRecipe bool `json:"recordRecipe"`
}

// Tones a label is shown in. They match the UI's badge classes.
const (
	toneNone = ""
	toneOK   = "ok"
	toneWarn = "warn"
	toneBad  = "bad"
	toneDim  = "dim"
)

var statusText = map[Status]string{
	StatusQueued: "Queued", StatusRunning: "Downloading", StatusPaused: "Paused", StatusVerifying: "Verifying",
	StatusCompleted: "Completed", StatusFailed: "Failed", StatusMetadata: "Finding files", StatusChecking: "Checking files",
	StatusSeeding: "Seeding", StatusChoosing: "Waiting for you",
}

var statusTone = map[Status]string{
	StatusCompleted: toneOK, StatusSeeding: toneOK, StatusFailed: toneBad, StatusPaused: toneDim, StatusQueued: toneDim,
}

var linkText = map[LinkStatus]string{
	LinkPending: "Waiting", LinkProbing: "Checking link", LinkReady: "Ready", LinkResolving: "Getting link in browser",
	LinkNeedsPage: "Needs landing page", LinkRetrying: "Retrying soon", LinkFailed: "Failed", LinkMismatch: "Different file: excluded",
}

var linkTone = map[LinkStatus]string{
	LinkFailed: toneBad, LinkMismatch: toneBad, LinkResolving: toneWarn, LinkNeedsPage: toneWarn, LinkRetrying: toneWarn, LinkReady: toneOK,
}

// Present fills in what the UIs show for a download: its label and tone, each
// link's, the actions it offers, whether it has a partial file and the note on
// its progress line. Every UI shows these as they are (see ADR 0003), so the
// rules for what the engine's state means to a user live only here.
func Present(s Summary) Summary {
	torrent := s.Kind == KindTorrent
	choosing := s.Status == StatusChoosing
	known := s.Probed
	if torrent {
		known = s.Size > 0
	}
	finished := torrent && !s.Finished.IsZero() // complete: what counts now is the upload

	s.Label, s.Tone = statusText[s.Status], statusTone[s.Status]
	if s.Label == "" {
		s.Label = string(s.Status)
	}
	if torrent && s.Status == StatusCompleted {
		s.Label = "Finished" // done seeding
	}
	mismatch := s.hashResult != "" && s.hashResult != "match"
	switch {
	case s.Status == StatusCompleted && s.checking:
		s.Label, s.Tone = statusText[StatusVerifying], toneNone
	case s.Status == StatusCompleted && mismatch:
		s.Label, s.Tone, s.Error = "Checksum mismatch", toneBad, s.hashResult
	case s.Status == StatusPaused && s.WaitVPN:
		s.Label = "Waiting for VPN" // not a pause the user made: it goes on by itself
	case s.Status == StatusPaused && s.WaitDrive:
		s.Label = "Waiting for drive"
	case s.Status == StatusFailed && s.Folder != nil && s.Folder.ExtractFailed:
		s.Label = "Extraction failed" // the download itself went on until then
	}

	switch s.Status {
	case StatusRunning, StatusVerifying, StatusQueued, StatusMetadata, StatusChecking, StatusSeeding:
		s.Actions.Pause = true
	case StatusChoosing, StatusCompleted:
	default:
		s.Actions.Resume = true
	}
	s.Actions.ShowInFolder = known && !choosing
	s.Actions.Remove, s.Actions.Cancel = !choosing, choosing
	s.PartialFile = s.Status != StatusCompleted && !finished
	s.Actions.Open = known && (s.Status == StatusCompleted || s.Status == StatusSeeding)
	s.Actions.DeleteFile = known && s.Status == StatusCompleted
	s.Actions.Again = !torrent && s.Status == StatusCompleted && s.URL != ""
	if !torrent && s.Status != StatusCompleted {
		_, _, inSet := Splittable(s.Filename)
		if s.RenameNote = renameBlock(s.Folder != nil && s.Folder.On, inSet); s.RenameNote == "" {
			s.Actions.Rename = true
		}
	}

	switch {
	case choosing && len(s.Files) == 0:
		s.Note = "Not in the swarm yet: finding the files needs peers"
	case choosing:
		s.Note = ""
	case finished:
		s.Note = "complete"
	case s.Status == StatusCompleted:
		s.Note = ""
		if s.hashResult == "match" && !s.checking {
			s.Note = matched(s.SHA256 != "", s.MD5 != "")
			if s.serverSHA || s.serverMD {
				s.Note = strings.Replace(matched(s.serverSHA, s.serverMD), " match", " from the server match", 1)
			}
		}
	case !known && torrent:
		s.Note = "Asking peers for the torrent's files…"
	case !known && s.Status == StatusQueued:
		s.Note = "Waiting in the queue" // the link is checked when it starts
	case !known && s.Status == StatusRunning:
		s.Note = "Checking the link…"
	case !known:
		s.Note = ""
	case !torrent && !s.RangeOK:
		s.Note = "main connection only"
	}

	if f := s.Folder; f != nil && f.On {
		switch {
		case f.Set != nil && f.Set.Note != "":
			s.Note = f.Set.Note
		case asksFolder(s):
			s.Note = joinNote(s.Note, "choose a folder to extract into")
			if s.Size > 0 && s.Done >= s.Size { // every byte is in: only the user's answer is missing
				s.Label, s.Tone = "Finished: waiting for extract location", toneWarn
			}
		case followsPart1(s):
			s.Note = joinNote(s.Note, "extracts into the folder chosen for part 1")
		case s.Status == StatusCompleted && f.Set != nil && !f.Set.Finished:
			s.Note = "kept until its set is extracted"
		case s.Status == StatusCompleted && f.Out != "" && f.Keeping == KeepAfter:
			s.Note = "Extracted to " + filepath.Base(f.Out) + " · archive kept"
		case s.Status == StatusCompleted && f.Out != "":
			s.Note = "Extracted to " + filepath.Base(f.Out)
		case s.Status == StatusCompleted:
		case f.ExtractFailed && s.Status == StatusFailed && s.Size > 0 && s.Done >= s.Size:
			s.Note = "downloaded, not extracted"
		case f.Ask != "":
			s.Note = joinNote(s.Note, "needs the archive's password")
		case f.Of > 0 && f.Keeping == KeepUntil || f.Of > 0 && f.Keeping == KeepAfter:
			s.Note = joinNote(s.Note, fmt.Sprintf("%s of %s files extracted, keeping the archive", thousands(f.Files), thousands(f.Of)))
		case f.Of > 0:
			s.Note = joinNote(s.Note, fmt.Sprintf("%s of %s files extracted", thousands(f.Files), thousands(f.Of)))
		}
		switch {
		case s.Status == StatusCompleted:
		case f.MovingNow:
			s.Label, s.Tone = "Moving…", toneNone
		case f.Moving != "" && s.Status != StatusRunning:
			s.Note = joinNote(s.Note, "moves to "+f.Moving+" when it resumes")
		}
		if f.Refetch > 0 && s.Status != StatusCompleted {
			s.Folder.MoveWarning = "Moving now re-downloads about " + human(f.Refetch)
		}
	}

	links := make(map[string]LinkSummary, len(s.Links))
	for id, l := range s.Links {
		links[id] = presentLink(l, s)
	}
	s.Links = links
	if why, down := everyLinkDown(s); down && !torrent && s.Status == StatusRunning {
		s.Label, s.Tone, s.Note = "Retrying", toneWarn, why
	}
	s.Section = sectionOf(s)
	// The row's square already says it is downloading, seeding, paused or
	// queued: a label that says only that is left off. "Moving…" is not.
	switch s.Status {
	case StatusRunning, StatusSeeding, StatusPaused, StatusQueued:
		s.Plain = s.Label == statusText[s.Status] && s.Tone != toneWarn && s.Tone != toneBad
	}
	return s
}

// The sections of the downloads list, in the order they are listed. The UIs
// keep their headings and nothing of the rule that puts a download in one.
const (
	SectionNeeds   = "needs"  // needs you
	SectionActive  = "active" // downloading
	SectionSeeding = "seeding"
	SectionQueued  = "queued"
	SectionPaused  = "paused"
	SectionDone    = "done"
)

// sectionRank orders the sections for a group's files.
var sectionRank = map[string]int{SectionNeeds: 0, SectionActive: 1, SectionSeeding: 2, SectionQueued: 3, SectionPaused: 4, SectionDone: 5}

// extractedWith is false for a part of a split archive whose Set isn't
// extracted yet: its file is fetched, but it is kept until then.
func extractedWith(s Summary) bool {
	return s.Folder == nil || s.Folder.Set == nil || s.Folder.Set.Finished
}

// asksFolder: a Download as folder waiting to be told where to extract. Of a
// split archive's parts only part 1 asks, fetched or not: the others take its answer.
func asksFolder(s Summary) bool {
	f := s.Folder
	if f == nil || !f.On || f.Into != "" {
		return false
	}
	if f.Set != nil {
		return !f.Set.Finished && partNumber(s.Filename) == 1
	}
	return s.Status != StatusCompleted
}

// followsPart1: a later part of a split archive whose part 1 is still asking
// where to extract.
func followsPart1(s Summary) bool {
	f := s.Folder
	return f != nil && f.On && f.Into == "" && f.Set != nil && !f.Set.Finished && partNumber(s.Filename) != 1
}

// partNumber is which part of a split archive a file is by its name: a plain
// x.rar is part 1, a plain x.zip the last.
func partNumber(name string) int {
	if _, part, ok := Splittable(name); ok {
		return part
	}
	if strings.EqualFold(filepath.Ext(name), ".rar") {
		return 1
	}
	return 0
}

// sectionOf says which section of the list a download is in. s has its links
// presented already (CanRetry).
func sectionOf(s Summary) string {
	done := s.Status == StatusCompleted && extractedWith(s)
	if f := s.Folder; s.Kind != KindTorrent && f != nil && f.On {
		asking := asksFolder(s)
		stuck := !done && (f.Ask != "" || (f.Set != nil && (len(f.Set.Missing) > 0 || f.Set.Failing)))
		if asking || stuck {
			return SectionNeeds
		}
	}
	_, retry := everyLinkDown(s) // also while a link checks again after its error: the row stays put
	for _, l := range s.Links {
		retry = retry || l.CanRetry
	}
	// A pause only for the VPN or a drive ends by itself, so it needs nobody.
	pausedWithError := s.Status == StatusPaused && s.Error != "" && !s.WaitVPN && !s.WaitDrive
	if s.Status == StatusFailed || s.Status == StatusChoosing || retry || pausedWithError {
		return SectionNeeds
	}
	switch s.Status {
	case StatusSeeding:
		return SectionSeeding
	case StatusQueued:
		return SectionQueued
	case StatusPaused:
		return SectionPaused
	case StatusCompleted:
		if done {
			return SectionDone
		}
	}
	return SectionActive // downloading, verifying, finding files, checking, or a part fetched while its archive extracts
}

// everyLinkDown: no link of a download is fetching, each is retrying, failed,
// or checking again after an error, with that error. why is the error when
// they share it. A link's first check has no error yet: it is not down.
func everyLinkDown(s Summary) (why string, down bool) {
	for _, l := range s.Links {
		if l.Status != LinkRetrying && l.Status != LinkFailed && l.Status != LinkProbing || l.Error == "" {
			return "", false
		}
		if why == "" {
			why = l.Error
		} else if why != l.Error {
			why = "No connection can reach the link yet: see Details"
		}
	}
	return why, why != ""
}

func joinNote(a, b string) string {
	if a == "" {
		return b
	}
	return a + " · " + b
}

// matched is the note for checksums that match the finished file.
func matched(sha, md bool) string {
	switch {
	case sha && md:
		return "SHA-256 and MD5 match"
	case sha:
		return "SHA-256 matches"
	case md:
		return "MD5 matches"
	}
	return ""
}

func presentLink(l LinkSummary, s Summary) LinkSummary {
	l.Label, l.Tone = linkText[l.Status], linkTone[l.Status]
	if l.Label == "" {
		l.Label = string(l.Status)
	}
	switch {
	case s.Kind == KindTorrent && l.Status == LinkReady:
		switch s.Status {
		case StatusSeeding:
			l.Label = "Seeding"
		case StatusRunning:
			l.Label = "Downloading"
		default:
			l.Label = "Connected"
		}
	case l.busy && (l.Status == LinkReady || l.Status == LinkRetrying): // Backoff
		l.Label, l.Tone = fmt.Sprintf("Server busy · %d of %d requests", l.allowed, l.maxConns), toneWarn
		l.Busy = true
	case l.Status == LinkReady && s.Status == StatusRunning && l.Conns > 0:
		l.Label = "Downloading"
	}
	l.CanRetry = l.Status == LinkRetrying || l.Status == LinkFailed || l.Status == LinkMismatch
	return l
}
