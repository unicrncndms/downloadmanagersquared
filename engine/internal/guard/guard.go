// Package guard turns a panic in one goroutine of a download, an extraction
// or a torrent into an error for that job, so the engine and every other
// download live on.
package guard

import (
	"errors"
	"fmt"
	"log"
	"runtime"
	"runtime/debug"
)

// ErrInternal is what the job fails with; the stack is in engine.log.
var ErrInternal = errors.New("internal error, see engine.log")

// Call runs f; a panic in it is logged and returned as an error naming where.
func Call(where string, f func() error) (err error) {
	_, err = Call2(where, func() (struct{}, error) { return struct{}{}, f() })
	return err
}

// Call2 is Call for a function with a result.
func Call2[T any](where string, f func() (T, error)) (v T, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = Recovered(where, p)
		}
	}()
	return f()
}

// Recovered logs a value recover returned, with the stack, and is the error
// the job fails with. Call it in the deferred function that recovered.
func Recovered(where string, p any) error {
	// A runtime error says what broke; any other value may hold remote data
	// (a name from an archive or a peer), so only its type is logged.
	what := fmt.Sprintf("%T", p)
	if re, ok := p.(runtime.Error); ok {
		what = re.Error()
	}
	log.Printf("panic in %s: %s\n%s", where, what, debug.Stack())
	return fmt.Errorf("%s: %w", where, ErrInternal)
}
