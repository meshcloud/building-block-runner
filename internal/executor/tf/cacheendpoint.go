package tf

import (
	"context"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/meshcloud/meshstack-cli/client/http"

	"github.com/meshcloud/building-block-runner/v2/internal/executor"
)

const (
	cacheHealthTimeout = 3 * time.Second
	cacheCliConfigFile = "cache.tfrc"
)

// cacheEnv points tofu and Nix at tf.cacheEndpoint. Without a healthy cache the run takes everything from its sources.
func (tfcmd *GenericCmd) cacheEnv() (map[string]string, error) {
	endpoint := strings.TrimSuffix(tfcmd.cfg.CacheEndpoint, "/")
	if endpoint == "" {
		return map[string]string{}, nil
	}
	if err := checkCacheHealth(tfcmd.ctx, endpoint); err != nil {
		slog.WarnContext(tfcmd.ctx, "running without the cache, as it is unhealthy", "endpoint", endpoint, "error", err)
		tfcmd.steps.sources.Logf("WARN: the cache %s does not answer, so this run downloads its providers and Nix packages from their sources: %v", endpoint, err)
		return map[string]string{}, nil
	}
	cliConfig, err := cacheCliConfig(os.Getenv("TF_CLI_CONFIG_FILE"), endpoint)
	if err != nil {
		return nil, err
	}
	cliConfigFile := filepath.Join(tfcmd.source.runDir, cacheCliConfigFile)
	if err := os.WriteFile(cliConfigFile, []byte(cliConfig), 0o600); err != nil {
		return nil, err
	}
	return map[string]string{
		"TF_CLI_CONFIG_FILE": cliConfigFile,
		"NIX_CONFIG":         strings.TrimPrefix(os.Getenv("NIX_CONFIG")+"\nextra-substituters = "+endpoint+"/nix", "\n"),
	}, nil
}

func checkCacheHealth(ctx context.Context, endpoint string) error {
	ctx, cancel := context.WithTimeout(ctx, cacheHealthTimeout)
	defer cancel()
	healthz, err := url.Parse(endpoint + "/healthz")
	if err != nil {
		return err
	}
	return http.IgnoreResponse(executor.NewHttpClient().DoRequest(ctx, http.MethodGet, healthz))
}

// cacheCliConfig adds the provider registry of the cache to the CLI config that the runner inherited, such as the
// dev_overrides of an image of main.
func cacheCliConfig(inherited, endpoint string) (string, error) {
	var config strings.Builder
	if inherited != "" {
		content, err := os.ReadFile(inherited)
		if err != nil {
			return "", fmt.Errorf("read TF_CLI_CONFIG_FILE: %w", err)
		}
		config.Write(content)
		config.WriteString("\n")
	}
	// A host block replaces the discovery of its host, so it names the module service of the registry as well.
	for _, registry := range []string{"registry.opentofu.org", "registry.terraform.io"} {
		fmt.Fprintf(&config, "host %q {\n  services = {\n    \"modules.v1\"   = %q\n    \"providers.v1\" = %q\n  }\n}\n",
			registry, "https://"+registry+"/v1/modules/", endpoint+"/"+registry+"/v1/providers/")
	}
	return config.String(), nil
}
