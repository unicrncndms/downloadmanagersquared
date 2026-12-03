package archive

import "testing"

func TestWindowsShortNameComponentsAreRefused(t *testing.T) {
	for _, name := range []string{"LONGFO~1/a.txt", "dir/FILE~12.TXT"} {
		if err := (outputNames{}).reserve(name, false); err == nil {
			t.Errorf("accepted %q", name)
		}
	}
	for _, name := range []string{"dir/report~final.txt", "dir/a~1b.txt", "chapter-name~1.txt", "doc~1.html", "a~1.b.c"} {
		if err := (outputNames{}).reserve(name, false); err != nil {
			t.Errorf("refused %q: %v", name, err)
		}
	}
}
