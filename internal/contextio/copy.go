// Package contextio copies streams with cancellation checks between reads.
// It does not own the streams or interrupt an in-flight kernel I/O operation.
package contextio

import (
	"context"
	"io"
)

// Copy transfers bytes until EOF or cancellation, checking context between reads.
// The caller owns both streams and any partial-file cleanup.
func Copy(ctx context.Context, destination io.Writer, source io.Reader) (int64, error) {
	written, err := io.Copy(destination, contextReader{ctx: ctx, source: source})
	if err == nil {
		err = ctx.Err()
	}
	return written, err
}

// CopyN copies exactly size bytes or returns an error, observing cancellation.
func CopyN(ctx context.Context, destination io.Writer, source io.Reader, size int64) (int64, error) {
	written, err := io.CopyN(destination, contextReader{ctx: ctx, source: source}, size)
	if err == nil {
		err = ctx.Err()
	}
	return written, err
}

type contextReader struct {
	ctx    context.Context
	source io.Reader
}

func (reader contextReader) Read(buffer []byte) (int, error) {
	if err := reader.ctx.Err(); err != nil {
		return 0, err
	}
	return reader.source.Read(buffer)
}
