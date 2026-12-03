package engine

import "testing"

func TestSpeedUnitSettingDefaultsToBytesAndRejectsOtherValues(t *testing.T) {
	t.Parallel()
	e, err := open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Shutdown()
	if got := e.SpeedUnit(); got != SpeedBytes {
		t.Fatalf("default speedUnit %q, want %q", got, SpeedBytes)
	}
	bits, junk := SpeedBits, "furlongs"
	if s, err := e.setSettings(settingsPatch{SpeedUnit: &bits, DownloadLimit: new(int64)}); err != nil || s.SpeedUnit != SpeedBits || e.SpeedUnit() != SpeedBits {
		t.Fatalf("after setting %q: %q, err %v", SpeedBits, s.SpeedUnit, err)
	}
	if s, err := e.setSettings(settingsPatch{SpeedUnit: &junk}); err != nil || s.SpeedUnit != SpeedBytes {
		t.Fatalf("an unknown unit gave %q, want %q, err %v", s.SpeedUnit, SpeedBytes, err)
	}
}
