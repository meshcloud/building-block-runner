package tf

import (
	"encoding/json/v2"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/meshcloud/building-block-runner/v2/internal/usage"
)

func writeManifest(t *testing.T, path string, elements ...string) {
	t.Helper()
	byName := map[string]any{}
	for _, element := range elements {
		byName[element] = map[string]any{"active": true}
	}
	content, err := json.Marshal(map[string]any{"version": 3, "elements": byName})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, content, 0o600))
}

func Test_NixTools_Used_ListsCalledWrappersAndAddedProfilePackages(t *testing.T) {
	dir := t.TempDir()
	manifest := filepath.Join(dir, "manifest.json")
	usedWrappers := filepath.Join(dir, "used")
	require.NoError(t, os.Mkdir(usedWrappers, 0o700))
	writeManifest(t, manifest, "nix", "opentofu")
	tools := nixTools{usedWrappers: usedWrappers, manifest: manifest}
	tools.imageProfile, _ = profilePackages(manifest)

	for _, attr := range []string{"google-cloud-sdk", "awscli2"} {
		require.NoError(t, os.WriteFile(filepath.Join(usedWrappers, attr), nil, 0o600))
	}
	writeManifest(t, manifest, "jq", "nix", "opentofu")

	assert.Equal(t, []usage.Tool{
		{Name: "awscli2", Source: usage.ToolSourceWrapper},
		{Name: "google-cloud-sdk", Source: usage.ToolSourceWrapper},
		{Name: "jq", Source: usage.ToolSourceProfile},
	}, tools.used(t.Context()))
}

func Test_NixTools_Used_WithoutNix_IsEmpty(t *testing.T) {
	dir := t.TempDir()
	tools := nixTools{usedWrappers: filepath.Join(dir, "used"), manifest: filepath.Join(dir, "manifest.json")}

	assert.Empty(t, tools.used(t.Context()))
}
