package mcp

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
)

// maxMessageBytes bounds one JSON-RPC message. Plane payloads (large page
// bodies, attachments metadata) can be big, so allow 32 MiB.
const maxMessageBytes = 32 << 20

// ServeStdio runs the newline-delimited JSON-RPC loop used by MCP stdio
// transport until stdin closes or the context is cancelled.
func (s *Server) ServeStdio(ctx context.Context) error {
	return s.ServeReadWriter(ctx, os.Stdin, os.Stdout)
}

// ServeReadWriter is ServeStdio with injectable streams (used by tests).
func (s *Server) ServeReadWriter(ctx context.Context, r io.Reader, w io.Writer) error {
	// Reading happens on its own goroutine: a blocking Read on stdin cannot see
	// a cancelled context, so a shutdown would otherwise wait for the next line
	// or for EOF. The reader goroutine ends with the stream; on cancellation it
	// is left blocked, which is the only option a generic io.Reader allows.
	lines := make(chan []byte)
	readErr := make(chan error, 1)
	go func() {
		defer close(lines)
		scanner := bufio.NewScanner(r)
		scanner.Buffer(make([]byte, 0, 64*1024), maxMessageBytes)
		for scanner.Scan() {
			line := scanner.Bytes()
			if len(trimSpace(line)) == 0 {
				continue
			}
			// Copy: the scanner reuses its buffer on the next Scan.
			msg := append([]byte(nil), line...)
			select {
			case lines <- msg:
			case <-ctx.Done():
				readErr <- ctx.Err()
				return
			}
		}
		if err := scanner.Err(); err != nil && !errors.Is(err, io.EOF) {
			readErr <- err
			return
		}
		readErr <- nil
	}()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case msg, ok := <-lines:
			if !ok {
				return <-readErr
			}
			resp := s.HandleBytes(ctx, msg)
			if resp == nil {
				continue
			}
			if _, err := w.Write(append(resp, '\n')); err != nil {
				return err
			}
			if f, ok := w.(interface{ Sync() error }); ok {
				_ = f.Sync()
			}
		}
	}
}
