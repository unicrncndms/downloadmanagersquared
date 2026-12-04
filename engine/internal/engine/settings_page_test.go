package engine

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestCleanHosts(t *testing.T) {
	t.Parallel()
	got := cleanHosts([]string{" HTTPS://www.Bank.example/files?x=1 ", "bank.example", "a.b:8080", "", "."})
	if want := []string{"bank.example", "a.b"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if cleanHosts(nil) == nil {
		t.Fatal("nil, want an empty list")
	}
}

func TestCheckSaveDir(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := checkSaveDir(dir); err != nil {
		t.Fatal(err)
	}
	if checkSaveDir(filepath.Join(dir, "nope")) == nil || checkSaveDir("") == nil {
		t.Fatal("a missing or empty folder passed")
	}
	f := filepath.Join(dir, "file")
	os.WriteFile(f, nil, 0o600)
	if checkSaveDir(f) == nil {
		t.Fatal("a file passed as a folder")
	}
}

func TestAlwaysCaptureCleaned(t *testing.T) {
	t.Parallel()
	s := defaultSettings()
	s.AlwaysCapture = []string{" HTTPS://www.Files.Example/x ", "files.example", ""}
	s.normalize()
	if len(s.AlwaysCapture) != 1 || s.AlwaysCapture[0] != "files.example" {
		t.Fatalf("got %v", s.AlwaysCapture)
	}
}

func TestRestoredKeepsConnections(t *testing.T) {
	t.Parallel()
	s := defaultSettings()
	s.Interfaces["a"] = &IfaceSettings{Connections: 8}
	s.MainInterface, s.TorrentPort, s.SeedRatio, s.NeverCapture, s.Theme = "a", 23456, 5, []string{"x.y"}, "dark"
	r := s.restored()
	if r.Interfaces["a"] == nil || r.MainInterface != "a" || r.TorrentPort != 23456 {
		t.Fatal("connections or port lost")
	}
	if r.SeedRatio != 1 || r.NeverCapture != nil || r.Theme != "" {
		t.Fatalf("not reset: %+v", r)
	}
}

func TestCapturePopupDefaultsOnAndKeepsAnExplicitOff(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "settings.json")
	for _, tc := range []struct {
		json string
		want bool
	}{{"{}", true}, {`{"showCapturePopup":false}`, false}} {
		if err := os.WriteFile(path, []byte(tc.json), 0o600); err != nil {
			t.Fatal(err)
		}
		if got, broken := loadSettings(path); broken || got.ShowCapturePopup != tc.want {
			t.Fatalf("loading %s: popup = %v, broken = %v", tc.json, got.ShowCapturePopup, broken)
		}
	}
}

func TestPeersPerLineDefaultsAndStaysInRange(t *testing.T) {
	t.Parallel()
	for in, want := range map[int]int{0: 100, -5: 100, 3: 10, 250: 250, 9000: 500} {
		s := defaultSettings()
		s.PeersPerLine = in
		s.normalize()
		if s.PeersPerLine != want {
			t.Fatalf("peersPerLine %d became %d, want %d", in, s.PeersPerLine, want)
		}
	}
}

func TestSlotlessTorrentsDefaultsAndStaysInRange(t *testing.T) {
	t.Parallel()
	for in, want := range map[int]int{0: 50, -5: 50, 1: 1, 200: 200, 90000: 1000} {
		s := defaultSettings()
		s.SlotlessTorrents = in
		s.normalize()
		if s.SlotlessTorrents != want {
			t.Fatalf("slotlessTorrents %d became %d, want %d", in, s.SlotlessTorrents, want)
		}
	}
}

func TestNormalizeClampsEachSetting(t *testing.T) {
	t.Parallel()
	d := defaultSettings()
	cases := []struct {
		name string
		set  func(*Settings)
		get  func(*Settings) float64
		want float64
	}{
		{"maxParallel low", func(s *Settings) { s.MaxParallel = 0 }, func(s *Settings) float64 { return float64(s.MaxParallel) }, 1},
		{"maxParallel high", func(s *Settings) { s.MaxParallel = 99 }, func(s *Settings) float64 { return float64(s.MaxParallel) }, 16},
		{"tint high", func(s *Settings) { s.Tint = 99 }, func(s *Settings) float64 { return float64(s.Tint) }, 50},
		{"tint low", func(s *Settings) { s.Tint = -3 }, func(s *Settings) float64 { return float64(s.Tint) }, 0},
		{"etaWindow low", func(s *Settings) { s.ETAWindowSec = 2 }, func(s *Settings) float64 { return float64(s.ETAWindowSec) }, float64(d.ETAWindowSec)},
		{"etaWindow high", func(s *Settings) { s.ETAWindowSec = 9000 }, func(s *Settings) float64 { return float64(s.ETAWindowSec) }, 3600},
		{"connections low", func(s *Settings) { s.DefaultConnections = 0 }, func(s *Settings) float64 { return float64(s.DefaultConnections) }, float64(d.DefaultConnections)},
		{"connections high", func(s *Settings) { s.DefaultConnections = 40 }, func(s *Settings) float64 { return float64(s.DefaultConnections) }, 32},
		{"seedRatio low", func(s *Settings) { s.SeedRatio = -5 }, func(s *Settings) float64 { return s.SeedRatio }, 0},
		{"uploadLimit negative", func(s *Settings) { s.UploadLimit = -1 }, func(s *Settings) float64 { return float64(s.UploadLimit) }, 0},
	}
	for _, c := range cases {
		s := defaultSettings()
		c.set(&s)
		s.normalize()
		if got := c.get(&s); got != c.want {
			t.Fatalf("%s: became %v, want %v", c.name, got, c.want)
		}
	}
}
