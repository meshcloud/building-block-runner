package executor

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/meshcloud/meshstack-cli/client"
)

const abortedByEarlierStep = "Aborted due to failure in an earlier step"

// Step is guarded by the mutex of its Reporter, which guards all its steps.
type Step struct {
	r           *Reporter
	id          string
	displayName string

	status      Status
	userMessage strings.Builder
	log         strings.Builder
	outputs     map[string]client.MeshBuildingBlockRunOutput
}

type stepKey struct{}

// Context adds the slog records of the returned context at info and above to the log of s, see NewStepLogHandler.
func (s *Step) Context(parent context.Context) context.Context {
	return context.WithValue(parent, stepKey{}, s)
}

func stepOf(ctx context.Context) *Step {
	step, _ := ctx.Value(stepKey{}).(*Step)
	return step
}

func (s *Step) Run(ctx context.Context, fn func(context.Context) error) error {
	s.r.mu.Lock()
	s.status = StatusInProgress
	s.r.mu.Unlock()

	err := fn(s.Context(ctx))

	s.r.mu.Lock()
	defer s.r.mu.Unlock()
	if err == nil {
		s.status = StatusSucceeded
		return nil
	}
	s.r.status = StatusFailed
	s.r.failure = err.Error()
	s.failLocked(err.Error())
	return err
}

// SetStatus leaves the status of the run alone, so a step can mirror the job of an external pipeline.
func (s *Step) SetStatus(status Status) {
	s.r.mu.Lock()
	defer s.r.mu.Unlock()
	s.status = status
}

func (s *Step) UserLogf(format string, args ...any) {
	s.r.mu.Lock()
	defer s.r.mu.Unlock()
	s.userMessage.WriteString(line(format, args...))
}

func (s *Step) SetOutputs(outputs map[string]client.MeshBuildingBlockRunOutput) {
	s.r.mu.Lock()
	defer s.r.mu.Unlock()
	s.outputs = outputs
}

func (s *Step) writeLine(text string) {
	s.r.mu.Lock()
	defer s.r.mu.Unlock()
	s.log.WriteString(text)
}

func (s *Step) running() bool {
	return s.status.Running()
}

func line(format string, args ...any) string {
	text := fmt.Sprintf(format, args...)
	if strings.HasSuffix(text, "\n") {
		return text
	}
	return text + "\n"
}

func (s *Step) failLocked(userMessage string) {
	s.status = StatusFailed
	if s.userMessage.Len() == 0 && userMessage != "" {
		s.userMessage.WriteString(line("%s", userMessage))
	}
	later := s.r.steps[slices.Index(s.r.steps, s)+1:]
	for _, step := range later {
		if step.status == StatusPending {
			step.status = StatusFailed
			step.log.WriteString(abortedByEarlierStep)
		}
	}
}

func (s *Step) update() client.MeshBuildingBlockRunStepStatusUpdate {
	var userMessage, systemMessage *string
	if s.userMessage.Len() > 0 {
		userMessage = new(s.userMessage.String())
	}
	if s.log.Len() > 0 {
		systemMessage = new(s.log.String())
	}
	return client.MeshBuildingBlockRunStepStatusUpdate{
		Id:            s.id,
		DisplayName:   s.displayName,
		Status:        new(string(s.status)),
		UserMessage:   userMessage,
		SystemMessage: systemMessage,
		Outputs:       s.outputs,
	}
}
