package testacc

import (
	"io/fs"
	"testing"

	"github.com/meshcloud/meshstack-cli/client"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/meshcloud/building-block-runner/v2/internal/testacc/harness"
	"github.com/meshcloud/building-block-runner/v2/internal/testacc/runnerproc"
)

const initFailedHint = "Check provider and / or backend config"

func TestAccInitFail(t *testing.T) {
	t.Parallel()
	s := requireSuite(t)
	failedRunLog := func(t *testing.T, files fs.FS, enforceLockFile bool) string {
		t.Helper()
		d := harness.Deploy(t, s, harness.Case{
			Files:              files,
			Bootstrap:          tfblockBootstrap(t),
			ImplementationType: "TERRAFORM",
			Runner:             runnerproc.Options{ForType: "tf"},
			// The destroy run would fail its init too.
			Vars: map[string]any{"purge_on_delete": true, "enforce_lock_file": enforceLockFile},
		})
		return d.RequireAction(t, client.BuildingBlockActionReviewErrors)
	}

	t.Run("MissingProvider", func(t *testing.T) {
		t.Parallel()

		runLog := failedRunLog(t, caseFiles(t), false)

		assert.Contains(t, runLog, "meshcloud/does-not-exist")
		assert.Contains(t, runLog, initFailedHint)
	})

	t.Run("MissingLockFile", func(t *testing.T) {
		t.Parallel()

		runLog := failedRunLog(t, caseFiles(t), true)

		assert.Contains(t, runLog, "the building block folder of the repository has no .terraform.lock.hcl")
		assert.NotContains(t, runLog, "meshcloud/does-not-exist")
	})

	t.Run("TerraformLockFile", func(t *testing.T) {
		t.Parallel()
		files, err := fs.Sub(caseFiles(t), "terraformlock")
		require.NoError(t, err)

		runLog := failedRunLog(t, files, true)

		assert.Contains(t, runLog, "removed registry.terraform.io/hashicorp/null 3.3.2")
		assert.Contains(t, runLog, "added registry.opentofu.org/hashicorp/null 3.3.2")
		assert.NotContains(t, runLog, initFailedHint)
	})

	t.Run("LockFileWithoutHashes", func(t *testing.T) {
		t.Parallel()
		files, err := fs.Sub(caseFiles(t), "withouthashes")
		require.NoError(t, err)

		runLog := failedRunLog(t, files, true)

		assert.Contains(t, runLog, "records no hashes for\n  registry.opentofu.org/hashicorp/null")
		assert.NotContains(t, runLog, initFailedHint)
	})
}
