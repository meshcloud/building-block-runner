package tf

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/meshcloud/building-block-runner/v2/internal/dispatcher"
	"github.com/meshcloud/building-block-runner/v2/internal/executor"
	"github.com/meshcloud/building-block-runner/v2/internal/executor/tf/tfbinary"
)

func (tfcmd *GenericCmd) preparePhases(tf *Facade, tfEnv *map[string]string) ([]phase, context.CancelFunc) {
	ctx, cancel := tfcmd.withInitTimeout(tfcmd.ctx, "the preparation (clone, tf install, init, workspace)")
	return []phase{
		{tfcmd.steps.sources, func(context.Context) (err error) {
			*tf, *tfEnv, err = tfcmd.prepareSources(tfcmd.steps.sources.Context(ctx))
			return err
		}},
		{tfcmd.steps.input, tfcmd.prepareInputs},
		{tfcmd.steps.initTf, func(context.Context) error {
			return tfcmd.initWorkspace(tfcmd.steps.initTf.Context(ctx), *tf)
		}},
		{tfcmd.steps.preRunScript, func(ctx context.Context) error { return tfcmd.preRunScriptPhase(ctx, *tfEnv) }},
	}, cancel
}

func (tfcmd *GenericCmd) prepareSources(ctx context.Context) (Facade, map[string]string, error) {
	if err := tfcmd.source.Fetch(ctx, tfcmd.cfg); err != nil {
		return nil, nil, timedOut(ctx, "the git clone", err)
	}
	binary, err := tfbinary.Resolve(ctx, filepath.Join(tfcmd.source.runDir, "tofu-bin"), tfcmd.run.terraform().TerraformVersion)
	if err != nil {
		return nil, nil, timedOut(ctx, "the tf install", err)
	}
	tfcmd.binary = binary
	if err = tfcmd.checkLockFileSource(); err != nil {
		return nil, nil, err
	}
	tf, err := NewFacade(tfcmd.moduleDir, binary, tfcmd.cfg.AbortGrace.Duration)
	if err != nil {
		return nil, nil, err
	}
	tfEnv, err := tfcmd.buildTfEnv(ctx)
	if err != nil {
		return nil, nil, err
	}
	if err := tf.SetEnv(tfEnv); err != nil {
		return nil, nil, err
	}
	return tf, tfEnv, nil
}

func (tfcmd *GenericCmd) prepareInputs(ctx context.Context) error {
	if _, err := tfcmd.saveInputFiles(ctx); err != nil {
		return err
	}
	if err := tfcmd.linkKeycloakWifToken(); err != nil {
		return err
	}
	return tfcmd.vars(ctx)
}

func (tfcmd *GenericCmd) linkKeycloakWifToken() error {
	tokenFile := tfcmd.keycloakWifTokenFile
	if tokenFile == "" {
		return nil
	}
	link := filepath.Join(tfcmd.moduleDir, dispatcher.KeycloakWifTokenModulePath)
	if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
		return err
	}
	return os.Symlink(tokenFile, link)
}

func (tfcmd *GenericCmd) initWorkspace(ctx context.Context, tf Facade) error {
	flush := logTofuTo(ctx, tf)
	defer flush()
	if err := tfcmd.init(ctx, tf); errors.Is(err, errLockFileChanged) || errors.Is(err, errLockFileWithoutHashes) {
		return err
	} else if err != nil {
		hint := initFailedHint
		if tfcmd.run.terraform().EnforceLockFile {
			hint += ". " + tfcmd.lockFileFix("Regenerate")
		}
		slog.InfoContext(ctx, fmt.Sprintf("Init with tf %s failed. %s", tfcmd.binary.Version, hint))
		return err
	}
	if err := tfcmd.useWorkspaceIfNeeded(ctx, tf); err != nil {
		return err
	}
	tfcmd.initialized = true
	return nil
}

func (tfcmd *GenericCmd) preRunScriptPhase(ctx context.Context, tfEnv map[string]string) error {
	userMessage, err := tfcmd.runPreRunScript(ctx, tfEnv)
	if userMessage != "" {
		tfcmd.steps.preRunScript.UserLogf("%s", userMessage)
	}
	return err
}

// logTofuTo returns the func that logs the last line of tofu's output.
func logTofuTo(ctx context.Context, tf Facade) (flush func()) {
	output := executor.NewStepLogWriter(ctx, slog.LevelInfo)
	tf.SetStdout(output)
	tf.SetStderr(output)
	return func() { _ = output.Close() }
}

func logTofuStderrTo(ctx context.Context, tf Facade) (flush func()) {
	stderr := executor.NewStepLogWriter(ctx, slog.LevelInfo)
	tf.SetStdout(io.Discard)
	tf.SetStderr(stderr)
	return func() { _ = stderr.Close() }
}
