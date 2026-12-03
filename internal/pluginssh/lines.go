package pluginssh

import (
	"bytes"
	"sync"
)

// maxPartialLine bounds a line still being written: longer lines are dropped from the line
// callback, not from the output.
const maxPartialLine = 64 << 10

// lineWriter keeps everything a command prints, on standard output and error alike, and
// hands each complete line to line, when there is one. SSH writes both streams from their
// own goroutines, hence the lock.
type lineWriter struct {
	lock    sync.Mutex
	all     bytes.Buffer
	partial []byte
	// discarding drops the rest of a line that grew too long.
	discarding bool
	line       func(string)
}

func (w *lineWriter) Write(value []byte) (int, error) {
	w.lock.Lock()
	defer w.lock.Unlock()
	w.all.Write(value)
	if w.line == nil {
		return len(value), nil
	}
	w.partial = append(w.partial, value...)
	for {
		end := bytes.IndexByte(w.partial, '\n')
		if end < 0 {
			break
		}
		if !w.discarding {
			w.line(string(bytes.TrimRight(w.partial[:end], "\r")))
		}
		w.discarding = false
		w.partial = w.partial[end+1:]
	}
	if len(w.partial) > maxPartialLine {
		w.partial, w.discarding = nil, true
	}
	return len(value), nil
}

func (w *lineWriter) bytes() []byte {
	w.lock.Lock()
	defer w.lock.Unlock()
	return bytes.Clone(w.all.Bytes())
}
