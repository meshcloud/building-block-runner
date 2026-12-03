package tf

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/hashicorp/terraform-exec/tfexec"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/meshcloud/building-block-runner/v2/internal/executor"
	"github.com/meshcloud/building-block-runner/v2/internal/usage"
)

type fakeState struct {
	Facade

	state   string
	pullErr error
	stdout  io.Writer
}

func (f *fakeState) StatePull(context.Context, ...tfexec.StatePullOption) (string, error) {
	return f.state, f.pullErr
}

func (f *fakeState) SetStdout(w io.Writer) { f.stdout = w }
func (*fakeState) SetStderr(io.Writer)     {}

func usageTestCmd(t *testing.T, behavior Behavior) *GenericCmd {
	t.Helper()
	uut := makeTestGenericCmd(t)
	uut.ctx = t.Context()
	uut.run.behavior = behavior
	uut.useWorkspaces = true
	uut.initialized = true
	require.NoError(t, os.CopyFS(uut.moduleDir, os.DirFS("testdata/usage/module")))
	lock, err := os.ReadFile("testdata/usage/lock.hcl")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(uut.moduleDir, lockFileName), lock, 0o600))
	return uut
}

func readState(t *testing.T) string {
	t.Helper()
	state, err := os.ReadFile("testdata/usage/state.json")
	require.NoError(t, err)
	return string(state)
}

func Test_WriteUsage_WritesTheRecordToTheUsageFile(t *testing.T) {
	usageFile := filepath.Join(t.TempDir(), "termination-log")
	t.Setenv(executor.EnvUsageFile, usageFile)
	uut := usageTestCmd(t, behaviorApply)
	preRunScript := "echo hello"
	uut.run.terraform().PreRunScript = &preRunScript
	tf := &fakeState{state: readState(t)}

	uut.writeUsage(tf)

	written, err := os.ReadFile(usageFile)
	require.NoError(t, err)
	assert.JSONEq(t, `{
		"mode": "apply",
		"preRunScript": true,
		"workspace": true,
		"backend": "s3",
		"providers": {"example.com/acme/custom": "1.0.0", "hashicorp/aws": "6.12.0", "meshcloud/meshstack": "0.17.2"},
		"state": {"bytes": `+strconv.Itoa(len(tf.state))+`, "resources": 3, "mainProvider": "hashicorp/aws"}
	}`, string(written))
	assert.Equal(t, io.Discard, tf.stdout)
}

func Test_UsageRecord_OfTheMeshStackBackend_HasNoWorkspace(t *testing.T) {
	uut := usageTestCmd(t, behaviorDetect)
	uut.meshStackBackend = true
	uut.useWorkspaces = false

	record := uut.usageRecord(&fakeState{})

	assert.Equal(t, usage.Record{
		Mode:      "detect",
		Backend:   usage.BackendMeshStack,
		Providers: map[string]string{"example.com/acme/custom": "1.0.0", "hashicorp/aws": "6.12.0", "meshcloud/meshstack": "0.17.2"},
		State:     &usage.State{},
	}, record)
}

func Test_UsageRecord_OfADestroy_PullsNoState(t *testing.T) {
	record := usageTestCmd(t, behaviorDestroy).usageRecord(nil)

	assert.Equal(t, "destroy", record.Mode)
	assert.NotEmpty(t, record.Providers)
	assert.Nil(t, record.State)
}

func Test_UsageRecord_BeforeInit_HasNeitherProvidersNorState(t *testing.T) {
	uut := usageTestCmd(t, behaviorApply)
	uut.initialized = false
	require.NoError(t, os.Remove(filepath.Join(uut.moduleDir, "main.tf")))

	record := uut.usageRecord(nil)

	assert.Equal(t, usage.Record{Mode: "apply", Workspace: true, Backend: usage.BackendNone}, record)
}

func Test_UsageRecord_WhenTheStatePullFails_KeepsTheRest(t *testing.T) {
	record := usageTestCmd(t, behaviorApply).usageRecord(&fakeState{pullErr: errors.New("backend unreachable")})

	assert.Nil(t, record.State)
	assert.Len(t, record.Providers, 3)
}

func Test_MeasureState_CountsManagedInstancesPerProvider(t *testing.T) {
	for name, test := range map[string]struct {
		state    string
		expected usage.State
	}{
		"no state":    {state: "", expected: usage.State{}},
		"empty state": {state: `{"version":4,"resources":[]}`, expected: usage.State{}},
		"tie takes the first name": {
			state: `{"resources":[{"mode":"managed","provider":"provider[\"registry.opentofu.org/hashicorp/random\"]","instances":[{}]},` +
				`{"mode":"managed","provider":"provider[\"registry.terraform.io/hashicorp/null\"]","instances":[{}]}]}`,
			expected: usage.State{Resources: 2, MainProvider: "hashicorp/null"},
		},
		"the built-in provider is never the main provider": {
			state: `{"resources":[{"mode":"managed","provider":"provider[\"terraform.io/builtin/terraform\"]","instances":[{},{}]},` +
				`{"mode":"managed","provider":"provider[\"registry.opentofu.org/hashicorp/aws\"]","instances":[{}]}]}`,
			expected: usage.State{Resources: 3, MainProvider: "hashicorp/aws"},
		},
		"only the built-in provider": {
			state:    `{"resources":[{"mode":"managed","provider":"provider[\"terraform.io/builtin/terraform\"]","instances":[{}]}]}`,
			expected: usage.State{Resources: 1},
		},
	} {
		t.Run(name, func(t *testing.T) {
			measured, err := measureState([]byte(test.state))
			require.NoError(t, err)
			test.expected.Bytes = len(test.state)
			assert.Equal(t, test.expected, *measured)
		})
	}

	t.Run("an unreadable state keeps its size", func(t *testing.T) {
		measured, err := measureState([]byte("encrypted"))
		require.Error(t, err)
		assert.Equal(t, usage.State{Bytes: 9}, *measured)
	})
}

func Test_LockedProviders_WithoutLockFile_IsEmpty(t *testing.T) {
	providers, err := lockedProviders(os.DirFS(t.TempDir()))
	require.NoError(t, err)
	assert.Empty(t, providers)
}
