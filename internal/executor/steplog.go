package executor

import (
	"context"
	"log/slog"
	"strings"
)

type stepLogHandler struct {
	next slog.Handler
}

// NewStepLogHandler adds a record at info and above whose context carries a step, see Step.Context, to the log of that
// step, which meshStack shows. next gets such a record at info as debug, and at warn and above at its level.
func NewStepLogHandler(next slog.Handler) slog.Handler {
	return stepLogHandler{next}
}

func (h stepLogHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return level >= slog.LevelInfo && stepOf(ctx) != nil || h.next.Enabled(ctx, level)
}

func (h stepLogHandler) Handle(ctx context.Context, record slog.Record) error {
	step := stepOf(ctx)
	if step == nil || record.Level < slog.LevelInfo {
		return h.next.Handle(ctx, record)
	}
	step.writeLine(stepLogLine(ctx, record))
	level := record.Level
	if level < slog.LevelWarn {
		level = slog.LevelDebug
	}
	if !h.next.Enabled(ctx, level) {
		return nil
	}
	process := slog.NewRecord(record.Time, level, record.Message, record.PC)
	record.Attrs(func(attr slog.Attr) bool {
		process.AddAttrs(attr)
		return true
	})
	process.AddAttrs(slog.String("step", step.id))
	return h.next.Handle(ctx, process)
}

// WithAttrs keeps attrs, such as the run, out of the step log.
func (h stepLogHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return stepLogHandler{h.next.WithAttrs(attrs)}
}

func (h stepLogHandler) WithGroup(name string) slog.Handler {
	return stepLogHandler{h.next.WithGroup(name)}
}

func stepLogLine(ctx context.Context, record slog.Record) string {
	var line strings.Builder
	switch {
	case record.Level >= slog.LevelError:
		line.WriteString("Error: ")
	case record.Level >= slog.LevelWarn:
		line.WriteString("Warning: ")
	}
	line.WriteString(strings.TrimSuffix(record.Message, "\n"))
	if record.NumAttrs() == 0 {
		line.WriteByte('\n')
		return line.String()
	}
	line.WriteByte(' ')
	attrs := slog.NewRecord(record.Time, record.Level, "", 0)
	record.Attrs(func(attr slog.Attr) bool {
		attrs.AddAttrs(attr)
		return true
	})
	_ = slog.NewTextHandler(&line, &slog.HandlerOptions{ReplaceAttr: withoutBuiltinAttrs}).Handle(ctx, attrs)
	return line.String()
}

func withoutBuiltinAttrs(groups []string, attr slog.Attr) slog.Attr {
	if len(groups) == 0 && (attr.Key == slog.TimeKey || attr.Key == slog.LevelKey || attr.Key == slog.MessageKey) {
		return slog.Attr{}
	}
	return attr
}
