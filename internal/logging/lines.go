package logging

// lines.go: the stderr of a child process, line by line. exec copies it into Write from its own
// goroutine, and the chunks arrive however they like (a line broke mid-word). One implementation
// for the hub's music (Soloist, pulseaudio) and stdio MCP servers; there used to be two copies.

import (
	"bytes"
	"io"
	"sync"
)

// Lines is an io.Writer that splits the stream into lines and hands each to emit without the
// newline (and without a \r before it). A tail longer than max without a newline goes out as is:
// a process that never prints one must not eat memory.
func Lines(max int, emit func(line string)) io.Writer { return &lineWriter{max: max, emit: emit} }

type lineWriter struct {
	max  int
	emit func(string)

	mu  sync.Mutex
	buf []byte
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf = append(w.buf, p...)
	for {
		i := bytes.IndexByte(w.buf, '\n')
		if i < 0 {
			break
		}
		w.emit(string(bytes.TrimRight(w.buf[:i], "\r")))
		w.buf = w.buf[i+1:]
	}
	if len(w.buf) > w.max {
		w.emit(string(w.buf))
		w.buf = nil
	}
	return len(p), nil
}
