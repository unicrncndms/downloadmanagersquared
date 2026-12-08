package engine

import "testing"

func TestCleanRegionList(t *testing.T) {
	got, err := cleanRegionList([]string{" DE ", "de", "us_new-york", "", "NL"})
	if err != nil || len(got) != 3 || got[0] != "de" || got[1] != "us_new-york" || got[2] != "nl" {
		t.Fatalf("got %v %v", got, err)
	}
	if _, err := cleanRegionList([]string{"de/../x"}); err == nil {
		t.Error("a path-like entry was taken")
	}
	if _, err := cleanRegionList(make([]string, maxRegionRules+1)); err == nil {
		t.Error("an endless list was taken")
	}
}
