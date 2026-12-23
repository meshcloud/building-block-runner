package tf

import (
	"context"
	"errors"
	"fmt"

	"github.com/hashicorp/terraform-exec/tfexec"
	"github.com/meshcloud/meshstack-cli/client"
)

type PlanCommand struct {
	GenericCmd

	artifacts client.MeshBuildingBlockRunClient
}

func (tfcmd *PlanCommand) execute() error {
	var tf Facade
	var tfEnv map[string]string
	prepare, cancelPreparation := tfcmd.preparePhases(&tf, &tfEnv)
	defer cancelPreparation()
	defer func() { tfcmd.writeUsage(tf) }()
	return tfcmd.runPhases(append(prepare,
		phase{tfcmd.steps.execute, func(ctx context.Context) error { return tfcmd.plan(ctx, tf) }},
	)...)
}

func (tfcmd *PlanCommand) plan(ctx context.Context, tf Facade) error {
	flush := logTofuTo(ctx, tf)
	defer flush()
	planFile := tfcmd.planFile()
	changed, err := tf.Plan(ctx, tfexec.Out(planFile), stateLockTimeout())
	if err != nil {
		return err
	}
	tfcmd.reporter.SetChangesDetected(changed)

	if _, found := tfcmd.run.Links["artifactUpload"]; !found {
		return errors.New("no artifact upload URL provided for DETECT run; cannot persist plan for a follow-up APPLY")
	}
	if err := tfcmd.artifacts.UploadArtifact(ctx, tfcmd.run.Metadata.Uuid, planFile); err != nil {
		return fmt.Errorf("failed to upload artifact: %w", err)
	}
	return nil
}
