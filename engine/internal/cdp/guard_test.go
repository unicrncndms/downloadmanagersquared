package cdp

import (
	"errors"
	"io"
	"testing"
)

// A panic in one of the Browser's goroutines ends that Browser, not the engine.
func TestAPanicInTheBrowsersGoroutineEndsOnlyTheBrowser(t *testing.T) {
	_, w := io.Pipe()
	b := &Browser{done: make(chan struct{}), w: w}
	func() {
		defer b.endOnPanic("the test")
		panic("boom")
	}()
	select {
	case <-b.done:
	default:
		t.Fatal("the Browser did not end")
	}
	if !errors.Is(b.err, ErrClosed) {
		t.Errorf("err = %v, want ErrClosed", b.err)
	}
}
