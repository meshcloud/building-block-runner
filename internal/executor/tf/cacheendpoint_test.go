package tf

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func cacheTestCmd(t *testing.T, endpoint string) (*GenericCmd, func() string) {
	t.Helper()
	uut := makeTestGenericCmd(t)
	var stepLog func() string
	uut.reporter, uut.steps, stepLog = newTestReporter(t)
	uut.ctx = t.Context()
	uut.source.runDir = t.TempDir()
	uut.cfg.CacheEndpoint = endpoint
	return uut, stepLog
}

func Test_CacheEnv_OfAHealthyCache_AddsItsRegistriesAndSubstituter(t *testing.T) {
	cache := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(cache.Close)
	inherited := filepath.Join(t.TempDir(), "dev-override.tfrc")
	require.NoError(t, os.WriteFile(inherited, []byte("provider_installation {\n  direct {}\n}\n"), 0o600))
	t.Setenv("TF_CLI_CONFIG_FILE", inherited)
	t.Setenv("NIX_CONFIG", "experimental-features = nix-command flakes")
	uut, _ := cacheTestCmd(t, cache.URL+"/")

	env, err := uut.cacheEnv()

	require.NoError(t, err)
	assert.Equal(t, "experimental-features = nix-command flakes\nextra-substituters = "+cache.URL+"/nix", env["NIX_CONFIG"])
	cliConfig, err := os.ReadFile(env["TF_CLI_CONFIG_FILE"])
	require.NoError(t, err)
	assert.Equal(t, "provider_installation {\n  direct {}\n}\n\n"+
		"host \"registry.opentofu.org\" {\n  services = {\n    \"modules.v1\"   = \"https://registry.opentofu.org/v1/modules/\"\n    \"providers.v1\" = \""+cache.URL+"/registry.opentofu.org/v1/providers/\"\n  }\n}\n"+
		"host \"registry.terraform.io\" {\n  services = {\n    \"modules.v1\"   = \"https://registry.terraform.io/v1/modules/\"\n    \"providers.v1\" = \""+cache.URL+"/registry.terraform.io/v1/providers/\"\n  }\n}\n",
		string(cliConfig))
}

func Test_CacheEnv_OfAnUnhealthyCache_WarnsAndRunsWithout(t *testing.T) {
	cache := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(cache.Close)
	uut, stepLog := cacheTestCmd(t, cache.URL)

	env, err := uut.cacheEnv()

	require.NoError(t, err)
	assert.Empty(t, env)
	assert.Contains(t, stepLog(), "WARN: the cache "+cache.URL+" does not answer")
}

func Test_CacheEnv_WithoutInheritedConfig_SetsOnlyTheSubstituter(t *testing.T) {
	cache := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(cache.Close)
	t.Setenv("TF_CLI_CONFIG_FILE", "")
	t.Setenv("NIX_CONFIG", "")
	uut, _ := cacheTestCmd(t, cache.URL)

	env, err := uut.cacheEnv()

	require.NoError(t, err)
	assert.Equal(t, "extra-substituters = "+cache.URL+"/nix", env["NIX_CONFIG"])
}
