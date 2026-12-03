package cache

import (
	"context"
	"io"
	"os"
	"sync"
)

// fetchFunc writes an object to w. It calls start with the size, -1 when unknown, before it writes the first byte, and
// it returns an error for an object that must not be stored, also after it wrote all of it.
type fetchFunc func(ctx context.Context, start func(size int64), w io.Writer) error

// fill is one upstream fetch into a temp file, which every request for the object reads while it grows. The readers
// read through the file descriptor of the fetch, so the file may be renamed into the store or removed meanwhile.
type fill struct {
	file *os.File

	mu      sync.Mutex
	changed chan struct{}
	started bool
	size    int64
	written int64
	done    bool
	err     error
	refs    int
}

func newFill(file *os.File) *fill {
	return &fill{file: file, changed: make(chan struct{}), size: -1, refs: 1}
}

func (f *fill) Write(p []byte) (int, error) {
	n, err := f.file.Write(p)
	f.update(func() { f.written += int64(n) })
	return n, err
}

// update changes the state under the lock and wakes the readers.
func (f *fill) update(change func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change()
	close(f.changed)
	f.changed = make(chan struct{})
}

func (f *fill) start(size int64) {
	f.update(func() {
		f.started = true
		f.size = size
	})
}

func (f *fill) finish(err error) {
	f.update(func() {
		f.done = true
		f.err = err
	})
	f.release()
}

func (f *fill) acquire() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refs++
}

func (f *fill) release() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refs--
	if f.refs == 0 {
		_ = f.file.Close()
	}
}

type fillState struct {
	started, done bool
	size, written int64
	err           error
	changed       <-chan struct{}
}

func (f *fill) state() fillState {
	f.mu.Lock()
	defer f.mu.Unlock()
	return fillState{started: f.started, done: f.done, size: f.size, written: f.written, err: f.err, changed: f.changed}
}

// awaitStart returns the size, or the error of a fetch that failed before its first byte.
func (f *fill) awaitStart(ctx context.Context) (int64, error) {
	for {
		state := f.state()
		if state.done && state.err != nil {
			return 0, state.err
		}
		if state.started || state.done {
			return state.size, nil
		}
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-state.changed:
		}
	}
}

// copyTo writes the object to w as it arrives, and fails when the fetch fails.
func (f *fill) copyTo(ctx context.Context, w io.Writer) error {
	buf := make([]byte, 64*1024)
	var offset int64
	for {
		state := f.state()
		for offset < state.written {
			n, err := f.file.ReadAt(buf[:min(int64(len(buf)), state.written-offset)], offset)
			if n > 0 {
				if _, werr := w.Write(buf[:n]); werr != nil {
					return werr
				}
				offset += int64(n)
			}
			if err != nil && err != io.EOF {
				return err
			}
		}
		if state.done {
			return state.err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-state.changed:
		}
	}
}
