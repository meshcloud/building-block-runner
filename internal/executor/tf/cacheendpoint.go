package tf

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const cacheCliConfigFile = "cache.tfrc"

// cacheEnv points tofu and Nix at tf.cacheEndpoint.
func (tfcmd *GenericCmd) cacheEnv() (map[string]string, error) {
	endpoint := strings.TrimSuffix(tfcmd.cfg.CacheEndpoint, "/")
	if endpoint == "" {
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
	for _, registry := range []struct{ host, cachePath string }{
		{"registry.opentofu.org", "/opentofu/v1/providers/"},
		{"registry.terraform.io", "/terraform/v1/providers/"},
	} {
		fmt.Fprintf(&config, "host %q {\n  services = {\n    \"modules.v1\"   = %q\n    \"providers.v1\" = %q\n  }\n}\n",
			registry.host, "https://"+registry.host+"/v1/modules/", endpoint+registry.cachePath)
	}
	return config.String(), nil
}
