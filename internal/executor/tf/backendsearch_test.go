package tf_test

import (
	"embed"
	"io/fs"
	"path"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/meshcloud/building-block-runner/v2/internal/executor/tf"
)

//go:embed testdata/backendsearch
var testBackendSearchDir embed.FS

func TestFindBackendConfig(t *testing.T) {
	getTestFs := func(t *testing.T) fs.FS {
		t.Helper()
		dir := path.Join("testdata/backendsearch", path.Base(t.Name()))
		fsys, err := fs.Sub(testBackendSearchDir, dir)
		require.NoError(t, err)
		return fsys
	}

	t.Run("hcl", func(t *testing.T) {
		backend, found, diags := tf.FindBackendConfig(getTestFs(t))
		require.Empty(t, diags)
		assert.True(t, found)
		assert.Equal(t, tf.BackendConfig{Type: "http", File: "test.tf"}, backend)
	})

	t.Run("json", func(t *testing.T) {
		backend, found, diags := tf.FindBackendConfig(getTestFs(t))
		require.Empty(t, diags)
		assert.True(t, found)
		assert.Equal(t, tf.BackendConfig{Type: "http", File: "test.tf.json"}, backend)
	})

	t.Run("json list", func(t *testing.T) {
		backend, found, diags := tf.FindBackendConfig(getTestFs(t))
		require.Empty(t, diags)
		assert.True(t, found)
		assert.Equal(t, tf.BackendConfig{Type: "http", File: "testlist.tf.json"}, backend)
	})

	t.Run("commented out", func(t *testing.T) {
		backend, found, diags := tf.FindBackendConfig(getTestFs(t))
		require.Empty(t, diags)
		assert.False(t, found)
		assert.Zero(t, backend)
	})

	t.Run("broken config", func(t *testing.T) {
		backend, found, diags := tf.FindBackendConfig(getTestFs(t))
		require.Len(t, diags, 4)
		assert.False(t, found)
		assert.Zero(t, backend)
	})
}
