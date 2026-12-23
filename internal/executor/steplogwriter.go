package executor

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"sync"
)

type stepLogWriter struct {
	ctx   context.Context //nolint:containedctx // an io.Writer takes no context, so it logs with the one it was made with.
	level slog.Level

	mu      sync.Mutex
	partial []byte
}

// NewStepLogWriter logs each line written to it as a record at level, for a ctx of Step.Context. Close logs the last
// line when it has no newline; the writer stays usable after Close.
func NewStepLogWriter(ctx context.Context, level slog.Level) io.WriteCloser {
	return &stepLogWriter{ctx: ctx, level: level}
}

func (w *stepLogWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.partial = append(w.partial, p...)
	lines, partial, found := bytes.CutLast(w.partial, []byte("\n"))
	if !found {
		return len(p), nil
	}
	for line := range bytes.SplitSeq(lines, []byte("\n")) {
		slog.LogAttrs(w.ctx, w.level, string(line))
	}
	w.partial = append(w.partial[:0], partial...)
	return len(p), nil
}

func (w *stepLogWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.partial) > 0 {
		slog.LogAttrs(w.ctx, w.level, string(w.partial))
		w.partial = w.partial[:0]
	}
	return nil
}
