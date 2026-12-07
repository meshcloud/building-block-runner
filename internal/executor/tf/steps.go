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
	run  func() error
}

func (tfcmd *GenericCmd) runPhases(phases ...phase) error {
	for _, p := range phases {
		if err := p.step.Run(func() error { return tfcmd.runPhase(p) }); err != nil {
			return err
		}
	}
	if tfcmd.run.terraform().Async {
		tfcmd.reporter.HandOver()
	}
	return nil
}

func (tfcmd *GenericCmd) runPhase(p phase) error {
	err := p.run()
	if err == nil {
		return nil
	}
	slog.InfoContext(tfcmd.ctx, "the tf run failed", "error", err)
	message := err.Error()
	if strings.HasPrefix(message, "exit status ") {
		message = fmt.Sprintf("command failed (%s) — check the step logs above for error details.", message)
	}
	p.step.Logf("%s", message)
	switch {
	case errors.Is(tfcmd.ctx.Err(), context.DeadlineExceeded):
		message = fmt.Sprintf("execution step stopped: %v", context.Cause(tfcmd.ctx))
		p.step.Logf("%s", message)
	case errors.Is(tfcmd.ctx.Err(), context.Canceled):
		message = fmt.Sprintf("execution step cancelled: %v", context.Cause(tfcmd.ctx))
		p.step.Logf("%s", message)
	}
	return errors.New(message)
}
