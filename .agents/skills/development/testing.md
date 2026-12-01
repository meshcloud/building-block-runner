# Go Testing

## Mandatory

- **Acceptance tests first.** `internal/testacc` and the terraform provider's suite run real runs. Cover a change there
  when a run can show it, in the same pull request.
- **Write a unit test only for logic with real branches that a run cannot reach reliably**, such as type mapping, config
  precedence and exit codes. A change does not need a new test of its own.
- **Never write a trivial unit test.** It restates the code and fails only when someone changes that code on purpose.
  Examples: a table of URLs for a function that calls `strings.TrimSpace` and `JoinPath`, a test of a one-line helper, or
  a new `_test.go` file whose only job is to cover the line you just changed. When neither kind of test fits, add none
  and say so in the pull request.
- Test naming: `Test_<Condition>_<ExpectedOutcome>` (e.g. `Test_PlanSucceeded_ArtifactInStatusUpdate`).
- **Test observable outcomes, not implementation details.** Assert on externally visible results (e.g. HTTP request bodies sent, status update payloads, files written) rather than on internal function call sequences or private state. Avoid mocking just to verify that a method was called; verify the effect instead.
- A test that starts a run process starts the test binary. Its `TestMain` acts as the run with a fake executor when
  `RUNNER_RUN_JSON` is set, as in `internal/dispatcher/process`.

## Libraries in Use

- Assertions: `github.com/stretchr/testify/assert` + `require`
- Snapshot tests: `github.com/sebdah/goldie/v2` — for complex expected outputs; golden files live in `testdata/`, regenerate with `go test ./<package>/... -update`
- Fakes: hand-rolled — do NOT introduce mock libraries
- Do NOT write a fake `client.MeshBuildingBlockRunClient` that scripts meshStack's answers to a run, such as an error on a
  status update. How a run talks to meshStack is tested in `internal/testacc` against a real meshStack; a mock pipeline
  there forces an order of events, as `mockpipeline.Options.ReportInTrigger` ends the run before the hand-over.

## Running Tests

```bash
# All tests, once per build tag an image uses
task test

# Specific package with verbose output
go test ./internal/executor/tf/... -v

# Single test by name
go test ./internal/executor/tf/... -run Test_PlanSucceeded -v
```

## Acceptance tests (`internal/testacc`)

- One `TestAcc<Case>` per folder `testdata/<case>`; its variants are `t.Run` subtests. `caseFiles(t)` derives the
  folder from the test name, `TestAccStalePlan` reads `testdata/staleplan`. A test without testdata needs nothing.
- A case sees only its own folder, as an `fs.FS` from the embedded `testdata`. A case with a module only borrows the
  bootstrap of `tfblock` through `tfblockBootstrap(t)` at the call site.
- The harness lives in subpackages: `harness` (suite, deploy, bootstrap), `runnerproc` (the runner process and its
  JSON log), `keycloak`, `mockpipeline`, `mockgithub`, `mockgitlab`, `mockazuredevops`, `sshgit` and `toxiproxy`.
- Every exported function of a subpackage takes `t *testing.T` first and no `context.Context`: it uses
  `t.Context()`, and `context.WithoutCancel(t.Context())` in a `t.Cleanup`, where `t.Context()` is already canceled.
  The exceptions are what a mock's HTTP handler calls, as a handler has no `t`, and methods of plain data.
  A mock server or a Keycloak client belongs to one test and stops in its `t.Cleanup`.
- `depguard` keeps `internal/testacc` out of non-test code.
