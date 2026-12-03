package cdp

import (
	"context"
	"io"
	"testing"
	"time"
)

// Review 07: a browser that stops reading its pipe must not hold a call past
// its deadline, nor the calls queued behind it.
func TestReview07BlockedWrite(t *testing.T) {
	_, toW := io.Pipe()   // engine -> browser: nobody reads
	fromR, _ := io.Pipe() // browser -> engine: silent
	b := newBrowser(fromR, toW, nil)
	t.Cleanup(b.Close) // also frees a Write the bug leaves blocked
	res := make(chan error, 2)
	for range 2 {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
			defer cancel()
			_, err := b.Call(ctx, "", "Target.getTargets", nil)
			res <- err
		}()
	}
	for range 2 {
		select {
		case err := <-res:
			if err == nil {
				t.Fatal("a call to a browser that reads nothing succeeded")
			}
		case <-time.After(3 * time.Second):
			t.Fatal("a call with a 300 ms deadline was still blocked after 3 s")
		}
	}
}
