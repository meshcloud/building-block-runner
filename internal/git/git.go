// Package git runs the git binary for a run.
package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/meshcloud/building-block-runner/v2/internal/executor"
	"github.com/meshcloud/building-block-runner/v2/internal/ssh"
)

type Options struct {
	Ssh ssh.Config
	// BaseEnv is the environment of a git process before Env.
	BaseEnv map[string]string
}

// Env configures every git process of a run, including tofu's module fetches. An https transfer that stalls below
// 1 KB/s for a minute fails, so that a retry gets a chance.
func (o Options) Env() map[string]string {
	return map[string]string{
		"GIT_TERMINAL_PROMPT": "0",
		"GIT_SSH_COMMAND":     o.Ssh.Command(),
		"GIT_CONFIG_COUNT":    "2",
		"GIT_CONFIG_KEY_0":    "http.lowSpeedLimit",
		"GIT_CONFIG_VALUE_0":  "1000",
		"GIT_CONFIG_KEY_1":    "http.lowSpeedTime",
		"GIT_CONFIG_VALUE_1":  "60",
	}
}

type CloneOptions struct {
	Options

	// Ref is a branch, tag or commit to check out; empty keeps the default branch.
	Ref      string
	Attempts int
}

// Clone clones url into dir, which it replaces, and retries a failure that a retry may fix. It writes the ssh config
// first and logs its progress to the step of ctx.
func Clone(ctx context.Context, url RepositoryUrl, dir string, opts CloneOptions) error {
	hint := ""
	if opts.Ssh.PrivateKey != "" && opts.Ssh.SkipHostKeyValidation {
		hint = " without host key validation"
	}
	slog.InfoContext(ctx, fmt.Sprintf("Cloning %s%s", url, hint))
	if err := opts.Ssh.Write(); err != nil {
		slog.InfoContext(ctx, fmt.Sprintf("Preparing the SSH config for %s failed: %v", url, err))
		return err
	}
	if err := clone(ctx, url, dir, opts); err != nil {
		return err
	}
	if opts.Ref != "" {
		if err := checkout(ctx, url, dir, opts); err != nil {
			return err
		}
	}
	slog.InfoContext(ctx, fmt.Sprintf("Cloned %s.", url))
	return nil
}

func clone(ctx context.Context, url RepositoryUrl, dir string, opts CloneOptions) error {
	wait := 2 * time.Second
	for attempt := 1; ; attempt++ {
		if err := os.RemoveAll(dir); err != nil {
			return err
		}
		var stderr bytes.Buffer
		cmd := opts.command(ctx, &stderr, "", "clone", "--quiet", "--", url.raw, dir)
		err := cmd.Run()
		refused := url.Anonymous() && containsAny(stderr.String(), refusals)
		logOutput(ctx, url, stderr.String(), refused)
		if err == nil {
			return nil
		}
		if refused {
			slog.InfoContext(ctx, url.Host()+" refused anonymous access: the repository is private, does not exist, or the host throttles anonymous clones.")
		}
		slog.InfoContext(ctx, fmt.Sprintf("git clone of %s failed in attempt %d of %d: %v", url, attempt, opts.Attempts, err))
		if attempt >= opts.Attempts || !refused && !isTransient(stderr.String()) {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(wait):
		}
		wait = min(2*wait, 8*time.Second)
	}
}

// logOutput masks the credentials of url, which git prints when it cannot ask for a password, and drops git's prompt
// failure of a refused anonymous clone, as it reads like missing credentials.
func logOutput(ctx context.Context, url RepositoryUrl, output string, refused bool) {
	mask := strings.NewReplacer(url.secrets()...)
	for line := range strings.Lines(output) {
		if refused && strings.Contains(line, "terminal prompts disabled") {
			continue
		}
		slog.InfoContext(ctx, mask.Replace(strings.TrimRight(line, "\r\n")))
	}
}

var (
	refusals = []string{
		"authentication failed", "could not read username", "could not read password", "invalid username or password",
		"repository not found", "returned error: 401", "returned error: 403", "returned error: 404",
	}
	permanentFailures = slices.Concat(refusals, []string{
		"permission denied", "host key verification failed", "does not appear to be a git repository",
	})
	transientFailures = []string{
		"could not resolve host", "temporary failure in name resolution", "timed out", "connection reset",
		"connection refused", "connection closed", "broken pipe", "early eof", "the remote end hung up unexpectedly",
		"rpc failed", "operation too slow", "transfer closed", "unexpected disconnect", "returned error: 5",
		"kex_exchange_identification", "ssl_read", "gnutls", "expected flush after ref listing",
	}
)

func isTransient(stderr string) bool {
	return !containsAny(stderr, permanentFailures) && containsAny(stderr, transientFailures)
}

func containsAny(stderr string, failures []string) bool {
	stderr = strings.ToLower(stderr)
	return slices.ContainsFunc(failures, func(failure string) bool { return strings.Contains(stderr, failure) })
}

func checkout(ctx context.Context, url RepositoryUrl, dir string, opts CloneOptions) error {
	slog.InfoContext(ctx, fmt.Sprintf("Checking out ref %s of %s", opts.Ref, url))
	hash, err := resolveRef(ctx, dir, opts)
	if err != nil {
		slog.InfoContext(ctx, fmt.Sprintf("Resolving ref %s of %s failed: %v", opts.Ref, url, err))
		return err
	}
	output := executor.NewStepLogWriter(ctx, slog.LevelInfo)
	defer func() { _ = output.Close() }()
	return opts.command(ctx, output, dir, "-c", "advice.detachedHead=false", "checkout", "--quiet", "--detach", hash, "--").Run()
}

func resolveRef(ctx context.Context, dir string, opts CloneOptions) (string, error) {
	for _, candidate := range []string{"refs/remotes/origin/" + opts.Ref, "refs/tags/" + opts.Ref, opts.Ref} {
		stderr := executor.NewStepLogWriter(ctx, slog.LevelInfo)
		cmd := opts.command(ctx, stderr, dir, "rev-parse", "--verify", "--quiet", "--end-of-options", candidate+"^{commit}")
		cmd.Stdout = nil
		out, err := cmd.Output()
		_ = stderr.Close()
		if err == nil {
			return strings.TrimSpace(string(out)), nil
		}
		if _, notFound := errors.AsType[*exec.ExitError](err); !notFound {
			return "", err
		}
	}
	return "", fmt.Errorf("ref %s is no branch, tag or commit", opts.Ref)
}

func (o Options) command(ctx context.Context, output io.Writer, dir string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", args...) //nolint:gosec // git takes the arguments that this package builds, each as its own argument.
	cmd.Dir = dir
	// exec takes the last value of a duplicate key.
	for _, env := range []map[string]string{o.BaseEnv, o.Env()} {
		for k, v := range env {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
	}
	cmd.Stdout = output
	cmd.Stderr = output
	return cmd
}
