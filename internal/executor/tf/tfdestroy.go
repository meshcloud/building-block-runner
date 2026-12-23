package tf

import (
	"context"

	"github.com/hashicorp/go-version"
	"github.com/hashicorp/terraform-exec/tfexec"
)

// Every version above 1.5.5 runs OpenTofu, which added the flag in 1.12.0.
var suppressForgetErrorsMinVersion = version.Must(version.NewVersion("1.12.0"))

type DestroyCommand struct {
	GenericCmd
}

func (tfcmd *DestroyCommand) execute() error {
	var tf Facade
	var tfEnv map[string]string
	prepare, cancelPreparation := tfcmd.preparePhases(&tf, &tfEnv)
	defer cancelPreparation()
	defer func() { tfcmd.writeUsage(tf) }()
	return tfcmd.runPhases(append(prepare,
		phase{tfcmd.steps.execute, func(ctx context.Context) error { return tfcmd.destroy(ctx, tf) }},
		phase{tfcmd.steps.output, func(ctx context.Context) error { return tfcmd.collectOutputsAndDeleteWorkspace(ctx, tf) }},
	)...)
}

func (tfcmd *DestroyCommand) destroy(ctx context.Context, tf Facade) error {
	flush := logTofuTo(ctx, tf)
	defer flush()
	// A destroy sees the inputs of the last apply, so the apply hands this run's token to the pipeline the destroy starts.
	if tfcmd.run.implementation().Async {
		if err := tf.Apply(ctx, stateLockTimeout()); err != nil {
			return err
		}
	}
	return tf.Destroy(ctx, destroyOptions(tfcmd.binary.Version)...)
}

func (tfcmd *DestroyCommand) collectOutputsAndDeleteWorkspace(ctx context.Context, tf Facade) error {
	if err := tfcmd.collectOutputs(ctx, tf); err != nil {
		return err
	}
	tfcmd.deleteWorkspaceIfNeeded(ctx, tf)
	return nil
}

// destroyOptions lets OpenTofu finish a destroy that forgets resources with lifecycle { destroy = false }.
func destroyOptions(tfVersion *version.Version) []tfexec.DestroyOption {
	options := []tfexec.DestroyOption{stateLockTimeout()}
	if tfVersion.LessThan(suppressForgetErrorsMinVersion) {
		return options
	}
	// terraform-exec has no option for this flag; Dir appends it as the last argument.
	return append(options, tfexec.Dir("-suppress-forget-errors"))
}
