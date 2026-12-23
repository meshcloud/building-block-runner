package tf

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	tfconfig "github.com/meshcloud/building-block-runner/v2/internal/config/tf"
	"github.com/meshcloud/building-block-runner/v2/internal/git"
	"github.com/meshcloud/building-block-runner/v2/internal/ssh"
)

const (
	cloneDir = "tf"
	sshDir   = "ssh"
)

// gitOptions configures the clone of a run and tofu's module fetches.
func (r run) gitOptions(runDir string, cfg tfconfig.Config) git.Options {
	implementation := r.implementation()
	var privateKey string
	if implementation.SshPrivateKey != nil {
		privateKey = *implementation.SshPrivateKey
	}
	return git.Options{
		Ssh: ssh.Config{
			Dir:                   filepath.Join(runDir, sshDir),
			PrivateKey:            privateKey,
			KnownHost:             (*ssh.KnownHost)(implementation.KnownHost),
			SkipHostKeyValidation: cfg.SkipHostKeyValidation,
			// for a repository URL without a user, as GitHub, GitLab and Bitbucket expect
			User: "git",
		},
		BaseEnv: cleanSystemEnv(),
	}
}

// fetchSources needs no cleanup of its clone, as the parent removes the run dir.
func (tfcmd *GenericCmd) fetchSources(ctx context.Context) error {
	implementation := tfcmd.run.implementation()
	url, err := git.ParseRepositoryUrl(implementation.RepositoryUrl)
	if err != nil {
		slog.InfoContext(ctx, "The repository URL of the building block definition is invalid.", "error", err)
		return err
	}
	var ref string
	if implementation.RefName != nil {
		ref = *implementation.RefName
	}
	opts := git.CloneOptions{Options: tfcmd.git, Ref: ref, Attempts: tfcmd.cfg.InitRetries + 1}
	if err := git.Clone(ctx, url, filepath.Join(tfcmd.runDir, cloneDir), opts); err != nil {
		return err
	}
	if path := implementation.RepositoryPath; path != nil {
		if _, err := os.Stat(tfcmd.moduleDir); err != nil {
			slog.InfoContext(ctx, fmt.Sprintf("The path '%s' does not exist in %s, check the repository settings of the building block definition.", *path, url))
			return errors.New("specified path does not exist")
		}
	}
	return nil
}
