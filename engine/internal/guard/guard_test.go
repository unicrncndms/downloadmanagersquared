package guard

import (
	"errors"
	"testing"
)

func TestAPanicBecomesAnErrorAndAnErrorPassesThrough(t *testing.T) {
	err := Call("the test", func() error {
		var s []int
		_ = s[len(s)] // out of range: a runtime error
		return nil
	})
	if !errors.Is(err, ErrInternal) || err.Error() != "the test: internal error, see engine.log" {
		t.Errorf("err = %v", err)
	}
	plain := errors.New("plain")
	if err := Call("the test", func() error { return plain }); err != plain {
		t.Errorf("err = %v, want the function's own", err)
	}
	if v, err := Call2("the test", func() (int, error) { panic("a peer's name") }); v != 0 || !errors.Is(err, ErrInternal) {
		t.Errorf("v, err = %v, %v", v, err)
	}
}
