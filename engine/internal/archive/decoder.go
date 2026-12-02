package archive

import (
	"errors"
	"io"
)

// A decoder panic fails the current extraction without including the panic
// value, which may contain data from the archive.
var errDecoderPanic = errors.New("the archive decoder stopped unexpectedly")

// decoderCall protects one library operation. The extractor still owns
// cancellation, output files, and publication of completed entries.
func decoderCall[T any](call func() (T, error)) (value T, err error) {
	defer func() {
		if recover() != nil {
			err = errDecoderPanic
		}
	}()
	return call()
}

type decoderReader struct{ io.Reader }

func (r decoderReader) Read(p []byte) (int, error) {
	return decoderCall(func() (int, error) { return r.Reader.Read(p) })
}

func decoderClose(close func() error) error {
	_, err := decoderCall(func() (struct{}, error) { return struct{}{}, close() })
	return err
}

func closeDecoder(close func() error, err *error) {
	if closeErr := decoderClose(close); *err == nil && errors.Is(closeErr, errDecoderPanic) {
		*err = closeErr
	}
}
