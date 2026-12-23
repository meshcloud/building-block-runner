package executor

import (
	"bytes"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func stepLogger(processLevel slog.Level) (*slog.Logger, *bytes.Buffer) {
	var processLog bytes.Buffer
	handler := slog.NewTextHandler(&processLog, &slog.HandlerOptions{Level: processLevel, ReplaceAttr: withoutTime})
	return slog.New(NewStepLogHandler(handler)).With("run", "run-1"), &processLog
}

func withoutTime(_ []string, attr slog.Attr) slog.Attr {
	if attr.Key == slog.TimeKey {
		return slog.Attr{}
	}
	return attr
}

func Test_ProcessLogAtWarn_StepLogGetsInfoWithOwnAttrsOnlyAndProcessLogTheWarning(t *testing.T) {
	logger, processLog := stepLogger(slog.LevelWarn)
	step := NewReporter(nil, "run-1", "source").Step("step-1", "Step")
	ctx := step.Context(t.Context())

	logger.InfoContext(ctx, "Cloned the repository", "ref", "main")
	logger.WarnContext(ctx, "The output is sensitive", "output", "a token")
	logger.DebugContext(ctx, "a debug record")
	logger.InfoContext(t.Context(), "a record of no step")

	assert.Equal(t, "Cloned the repository ref=main\nWarning: The output is sensitive output=\"a token\"\n", *step.update().SystemMessage)
	assert.Equal(t, "level=WARN msg=\"The output is sensitive\" run=run-1 output=\"a token\" step=step-1\n", processLog.String())
}

func Test_ProcessLogAtDebug_StepInfoInProcessLogAtDebug(t *testing.T) {
	logger, processLog := stepLogger(slog.LevelDebug)
	step := NewReporter(nil, "run-1", "source").Step("step-1", "Step")

	logger.InfoContext(step.Context(t.Context()), "Cloned the repository", "ref", "main")

	assert.Equal(t, "level=DEBUG msg=\"Cloned the repository\" run=run-1 ref=main step=step-1\n", processLog.String())
}

func Test_LinesWrittenInPieces_OneRecordPerLineAndCloseLogsTheLast(t *testing.T) {
	defaultLogger := slog.Default()
	slog.SetDefault(slog.New(NewStepLogHandler(slog.DiscardHandler)))
	t.Cleanup(func() { slog.SetDefault(defaultLogger) })
	step := NewReporter(nil, "run-1", "source").Step("step-1", "Step")
	output := NewStepLogWriter(step.Context(t.Context()), slog.LevelInfo)

	for _, piece := range []string{"Plan: 1 to ", "add\n\n\x1b[1mApply", " complete!\x1b[0m"} {
		_, err := output.Write([]byte(piece))
		require.NoError(t, err)
	}
	require.NoError(t, output.Close())

	assert.Equal(t, "Plan: 1 to add\n\n\x1b[1mApply complete!\x1b[0m\n", *step.update().SystemMessage)
}
