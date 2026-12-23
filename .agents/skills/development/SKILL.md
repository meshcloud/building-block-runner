---
name: development
description: How the runner's Go code is laid out and written - packages, values and pointers, modern Go idioms and the checks after every change. Use when writing, changing or reviewing Go code in this repository.
---
## Layout

One Go module at the repository root builds one binary, `cmd/runner`. The cache for tf runs is an nginx in `cache`,
with a flake and an image of its own; the runner side of the cache, `tf.cacheEndpoint`, is in `internal/executor/tf`.

- `internal/config` loads `runner-config.yml` (the new layout and the legacy ones) and validates it per mode.
- `internal/crypto` holds the private keys and decrypts the sensitive inputs of a run.
- `internal/git` clones the repository of a tf run and sets the git environment of tofu's module fetches.
  `git.RepositoryUrl` masks the userinfo whenever it is printed. `internal/ssh` writes the ssh config they use.
- `internal/poller` claims and decrypts runs and hands them to the dispatcher the build tags select. It builds the
  meshStack client with meshstack-cli's `auth.ResolveClient` and `config.Meshstack` as a `setting.FallbackSource`, so
  the `MESHSTACK_*` environment overrides the file, and reports FAILED for a run whose exit code says it did not
  deliver its status.
- `internal/dispatcher/process` (default) starts the binary again for each run, with the run JSON in `RUNNER_RUN_JSON`, an
  allowlisted env and stdin as lifeline. On a timeout it writes the reason to stdin and closes it.
- `internal/dispatcher/k8s` (`-tags k8s`) starts a Job per run on the building-block-runner image, or the image of
  its type's Job template, with the run mounted from a Secret. It reads the exit code from the Job conditions.
- `internal/executor` runs the run in `RUNNER_RUN_JSON` in this process, builds its meshStack client with
  `auth.ResolveClient` from the run token in its env, and reports through the `Step`s it declares on a
  `Reporter`, also after it registered; `Step.Run` sets a step's status and fails the run on an error, `Step.SetStatus` sets it
  alone. `Step.Run` passes its function the context of `Step.Context`: a slog record at info and above with it goes
  to the step's log, which meshStack shows. The process log gets such a record at debug for info, and at its own level
  for warn and error. Output of a command goes through `executor.NewStepLogWriter` at info, one record per line;
  close the writer to log the last line.
  The exit code of the run process is 0 when it delivered a final or handed-over status, 3 when it
  delivered FAILED, and anything else otherwise. The run logs through `slog.Default()` with the run's attributes; the
  poller adds the run to its context with `dispatcher.WithRun`.
- A record at info and above with a step in its context is for the customer: write it as a plain sentence with a
  capital letter, and add attributes only where a value is naturally a key and value. Log a detail that only helps to
  debug the runner at debug.
- Decide on a meshStack answer by its HTTP status only. meshStack's `errorCode` values are not a stable API, so never
  branch on one. A 4xx on a status report means meshStack keeps the status it has: log it and count the run as
  delivered, as nothing the runner resends changes it.
- `internal/testmeshstack` isolates that client in tests and answers the status calls of a run process.
- `internal/build` reads the module version and the git revision from the Go build info, which needs a build in a git
  checkout with its tags; the module path is `github.com/meshcloud/building-block-runner/v2`, so Go takes `v2.x.y` tags.
  `ImageTag` is the tag CI pushes the images of the build with.
- `internal/executor/tf`, `internal/executor/manual`, `internal/executor/gitlab`, `internal/executor/azuredevops` and
  `internal/executor/github` are the executors. Each registers itself with `executor.Register`, linked by
  `cmd/runner/executor_<type>.go` behind its build tag; a build without an executor tag links all of them.
  The pipeline executors call their service with meshstack-cli's `http.Client` and `http.WithoutRedirects()`.

`containers/Dockerfile` builds every image from `./cmd/runner`: run-controller with `-tags k8s` (no executor),
building-block-runner without a tag (every executor), every other image with the tag of its executor.
`cache/Dockerfile` builds the image building-block-runner-cache from the flake in `cache`.
`task container:build` builds the binary on the host and passes `BINARY=prebuilt`, so the image takes `bin/runner-linux-<arch>`.
`cmd/runner/deps_test.go` pins what each build links.

## Modern Go

Follow the `use-modern-go` skill of the `modern-go-guidelines` plugin, which `.claude/settings.json` enables. `go.mod`
pins the Go version it applies to. On top of it:

- A generic method needs a receiver with real state, such as `Deployment.Output[T]`. Otherwise write a generic
  function.
- `new(expression)` makes an inline pointer: `new("run-1")`, `new(int64(1))`. Do not add a `ptr`-style helper or a
  variable that only exists to take its address.
- Take the context of the caller. `context.Background()` and `context.TODO()` fail the lint outside a root such as
  `main` or `TestMain`; work that must outlive a cancel takes `context.WithoutCancel(ctx)`.
- Write the struct literal at the call site. A constructor that only fills defaults hides which fields a caller sets.

## Values, pointers and receivers

**A method takes a value receiver by default.** A value cannot be nil, so the method needs no nil check, and a caller
can pass a zero value. Take a pointer receiver only when the method changes its receiver, when the type must not be
copied (it holds a mutex or a lock file, say), or when a nil receiver means something. `recvcheck` keeps all methods
of a type on one kind of receiver, so one such method makes them all pointers.

**A constructor returns a value** unless one of these reasons applies. Values that share mutable state hold one
pointer to that state and stay values themselves.

**A field is a plain value** unless a caller must tell null from the zero value: `K8s.JobTtl` is nil until the
defaults apply, because 0 deletes a finished Job at once.

## Companion Files

- `testing.md` — Read before you add or change a test. It says which changes need a test and which never do, and covers test structure, libraries in use, and how to run tests.

## Mandatory Steps After Every Change

```bash
task lint -- --fix
task test
```

`task lint` and `task test` run once per build tag an image uses: none, `k8s`, `tf`, `manual`, `gitlab`, `azuredevops` and
`github`. Never skip formatting or tests. Fix all failures before finishing.
