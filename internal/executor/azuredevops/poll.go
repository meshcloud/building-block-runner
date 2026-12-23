package azuredevops

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"slices"
	"time"

	"github.com/meshcloud/meshstack-cli/client/http"

	"github.com/meshcloud/building-block-runner/v2/internal/executor"
)

const pollInterval = 10 * time.Second

type poller struct {
	ado      azureDevOps
	reporter *executor.Reporter
	trigger  *executor.Step
	steps    stageSteps
}

type stageStep struct {
	*executor.Step

	status        executor.Status
	state, result string
}

type stageSteps map[string]stageStep

func newPoller(ado azureDevOps, reporter *executor.Reporter, trigger *executor.Step) poller {
	return poller{ado: ado, reporter: reporter, trigger: trigger, steps: stageSteps{}}
}

func (p poller) await(ctx context.Context, run pipelineRun) error {
	for run.State != "completed" {
		select {
		case <-ctx.Done():
			p.cancel(ctx, run.Id)
			return context.Cause(ctx)
		case <-time.After(pollInterval):
		}
		polled, err := p.ado.run(ctx, run.Id)
		if err != nil {
			if httpErr, ok := errors.AsType[http.Error](err); ok && !httpErr.IsTemporary() {
				p.trigger.UserLogf("Could not read the status of the Azure DevOps pipeline run")
				slog.InfoContext(ctx, err.Error())
				return err
			}
			slog.WarnContext(ctx, "Could not poll the pipeline run, trying again.", "pipelineRun", run.Id, "error", err)
			continue
		}
		run = polled
		p.updateStages(ctx, run.Id)
	}
	return p.complete(ctx, run)
}

func (p poller) complete(ctx context.Context, run pipelineRun) error {
	slog.InfoContext(ctx, "The pipeline run completed.", "pipelineRun", run.Id, "state", run.State, "result", run.Result, "url", run.webUrl())
	message := run.Result.message()
	p.trigger.UserLogf("%s", message)
	if run.Result == "succeeded" {
		p.steps.close(executor.StatusSucceeded)
		return nil
	}
	p.steps.close(executor.StatusAborted)
	return errors.New(message)
}

func (p poller) cancel(ctx context.Context, runId int64) {
	ctx = context.WithoutCancel(ctx)
	p.steps.close(executor.StatusAborted)
	if err := p.ado.cancel(ctx, runId); err != nil {
		slog.WarnContext(ctx, "Could not cancel the pipeline run.", "pipelineRun", runId, "error", err)
		return
	}
	slog.InfoContext(ctx, "Canceled the pipeline run.", "pipelineRun", runId)
}

func (p poller) updateStages(ctx context.Context, runId int64) {
	records, err := p.ado.timeline(ctx, runId)
	if err != nil {
		slog.WarnContext(ctx, "Could not read the timeline of the pipeline run.", "pipelineRun", runId, "error", err)
		return
	}
	records = slices.DeleteFunc(records, func(record timelineRecord) bool { return record.Type != "Stage" || record.ParentId != "" })
	slices.SortStableFunc(records, func(a, b timelineRecord) int { return cmp.Compare(a.Order, b.Order) })
	for _, record := range records {
		p.steps.report(ctx, p.reporter, record)
	}
}

func (steps stageSteps) report(ctx context.Context, reporter *executor.Reporter, record timelineRecord) {
	step, seen := steps[record.Id]
	if !seen {
		step.Step = reporter.Step("ado-stage-"+record.Id, "Stage: "+record.displayName())
	}
	if seen && step.state == record.State && step.result == record.Result {
		return
	}
	step.state, step.result = record.State, record.Result
	var message string
	step.status, message = record.stepUpdate()
	steps[record.Id] = step
	step.SetStatus(step.status)
	step.UserLogf("%s", message)
	slog.InfoContext(step.Context(ctx), "The stage changed.",
		"state", cmp.Or(record.State, "unknown"), "result", cmp.Or(record.Result, "none"), "started", cmp.Or(record.StartTime, "-"), "finished", cmp.Or(record.FinishTime, "-"))
}

// close ends the stages that are still running, as the Reporter fails a run that ends with a running step.
func (steps stageSteps) close(status executor.Status) {
	for id, step := range steps {
		if step.status.Running() {
			step.status = status
			steps[id] = step
			step.SetStatus(status)
		}
	}
}

func (record timelineRecord) displayName() string {
	return cmp.Or(record.Name, "Unknown Stage")
}

func (record timelineRecord) stepUpdate() (executor.Status, string) {
	name := record.displayName()
	other := name + ": " + cmp.Or(record.State, "unknown") + " " + record.Result
	switch record.State {
	case "pending":
		return executor.StatusPending, name + " is pending"
	case "completed":
		switch record.Result {
		case "succeeded":
			return executor.StatusSucceeded, name + " completed successfully"
		case "succeededWithIssues":
			return executor.StatusSucceeded, name + " completed with issues"
		case "skipped":
			return executor.StatusSucceeded, name + " was skipped"
		case "failed":
			return executor.StatusFailed, name + " failed"
		case "abandoned":
			return executor.StatusFailed, name + " was abandoned"
		case "canceled":
			return executor.StatusAborted, name + " was canceled"
		}
	case "inProgress":
		return executor.StatusInProgress, name + " is running"
	}
	return executor.StatusInProgress, other
}

func (result runResult) message() string {
	switch result {
	case "succeeded":
		return "Azure DevOps pipeline completed successfully"
	case "failed":
		return "Azure DevOps pipeline failed"
	case "canceled":
		return "Azure DevOps pipeline was canceled"
	}
	return "Azure DevOps pipeline completed with unknown status"
}
