package tf

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/meshcloud/building-block-runner/v2/internal/executor"
)

const (
	StepSources      = "sources"
	StepInput        = "input"
	StepInitTf       = "init_tf"
	StepPreRunScript = "pre_run_script"
	StepExecuteTf    = "execute_tf"
	StepOutput       = "output"
	StepTrigger      = "trigger"
)

type tfSteps struct {
	sources, input, initTf, preRunScript, execute, output *executor.Step
}

func declareSteps(r *executor.Reporter, behavior Behavior, async bool) tfSteps {
	if async {
		trigger := r.Step(StepTrigger, "Prepare Run")
		return tfSteps{trigger, trigger, trigger, trigger, trigger, trigger}
	}
	steps := tfSteps{
		sources:      r.Step(StepSources, "Prepare Run and download Sources"),
		input:        r.Step(StepInput, "Initialize Inputs"),
		initTf:       r.Step(StepInitTf, "Initialize Terraform and select Workspace"),
		preRunScript: r.Step(StepPreRunScript, "Execute Pre-Run Script"),
	}
	switch behavior {
	case behaviorDetect:
		steps.execute = r.Step(StepExecuteTf, "Run Terraform Plan")
	case behaviorDestroy:
		steps.execute = r.Step(StepExecuteTf, "Run Terraform Destroy")
	default:
		steps.execute = r.Step(StepExecuteTf, "Run Terraform Apply")
	}
	if behavior != behaviorDetect {
		steps.output = r.Step(StepOutput, "Collect Outputs and clean up")
	}
	return steps
}

type phase struct {
	step *executor.Step
	run  func(context.Context) error
}

func (tfcmd *GenericCmd) runPhases(phases ...phase) error {
	for _, p := range phases {
		if err := p.step.Run(tfcmd.ctx, func(ctx context.Context) error { return tfcmd.runPhase(ctx, p) }); err != nil {
			return err
		}
	}
	if tfcmd.run.implementation().Async {
		tfcmd.reporter.HandOver()
	}
	return nil
}

func (tfcmd *GenericCmd) runPhase(ctx context.Context, p phase) error {
	err := p.run(ctx)
	if err == nil {
		return nil
	}
	message := err.Error()
	if strings.HasPrefix(message, "exit status ") {
		message = fmt.Sprintf("command failed (%s) — check the step logs above for error details.", message)
	}
	slog.InfoContext(ctx, message)
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		message = fmt.Sprintf("execution step stopped: %v", context.Cause(ctx))
		slog.InfoContext(ctx, message)
	case errors.Is(ctx.Err(), context.Canceled):
		message = fmt.Sprintf("execution step cancelled: %v", context.Cause(ctx))
		slog.InfoContext(ctx, message)
	}
	return errors.New(message)
}
