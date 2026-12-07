package config

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"uuid"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/parser"

	"github.com/meshcloud/building-block-runner/v2/internal/config/internal/envsubst"
	"github.com/meshcloud/building-block-runner/v2/internal/config/internal/legacy"
	"github.com/meshcloud/building-block-runner/v2/internal/config/tf"
	"github.com/meshcloud/building-block-runner/v2/internal/config/xtime"
	"github.com/meshcloud/building-block-runner/v2/internal/crypto"
)

type Config struct {
	Uuid uuid.UUID `yaml:"uuid" env:"UUID"`

	Meshstack  Meshstack     `yaml:"meshstack"`
	Crypto     crypto.Crypto `yaml:"crypto" envPrefix:"CRYPTO_"`
	Dispatcher Dispatcher    `yaml:"dispatcher" envPrefix:"DISPATCHER_"`

	Metrics *Metrics `yaml:"metrics" env:",init" envPrefix:"METRICS_"`
	K8s     *K8s     `yaml:"k8s" envPrefix:"K8S_"`

	Tf tf.Config `yaml:"tf" envPrefix:"TF_"`
}

func defaultConfig() Config {
	return Config{Dispatcher: defaultDispatcher(), Tf: tf.Default()}
}

func (cfg *Config) RunnerDir() string {
	return filepath.Join(os.TempDir(), "bb-runner-"+cfg.Uuid.String())
}

func FileFromEnv() string {
	return cmp.Or(os.Getenv("RUNNER_CONFIG_FILE"), os.Getenv("RUNCONTROLLER_CONFIG_FILE"), "runner-config.yml")
}

func LoadFile(ctx context.Context, path string) (Config, error) {
	data, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		slog.InfoContext(ctx, "config file does not exist, using defaults and environment", "path", path)
	case err != nil:
		return Config{}, err
	}
	cfg, err := Load(ctx, data)
	if err != nil {
		return Config{}, fmt.Errorf("config file %s: %w", path, err)
	}
	return cfg, nil
}

func Load(ctx context.Context, data []byte) (Config, error) {
	file, err := parser.ParseBytes(data, 0)
	if err != nil {
		return Config{}, withoutSource(err)
	}
	if len(file.Docs) > 1 {
		return Config{}, fmt.Errorf("config has %d yaml documents, expected one", len(file.Docs))
	}
	cfg := defaultConfig()
	if len(file.Docs) == 1 && file.Docs[0].Body != nil {
		if err := cfg.decode(ctx, file.Docs[0].Body); err != nil {
			return Config{}, err
		}
	}
	if err := applyEnvironment(ctx, &cfg); err != nil {
		return Config{}, fmt.Errorf("environment: %w", err)
	}
	// The init option of env allocates both pointers, also when no setting is given.
	if *cfg.Metrics == (Metrics{}) {
		cfg.Metrics = nil
	}
	if wif := cfg.Dispatcher.KeycloakWif; *wif == (KeycloakWif{}) {
		cfg.Dispatcher.KeycloakWif = nil
	} else {
		wif.TokenLifetime = cmp.Or(wif.TokenLifetime, xtime.Minutes(defaultKeycloakWifTokenLifetimeMinutes))
	}
	if added, err := cfg.Crypto.AddImplicitPrivateKeyFile(); err != nil {
		return Config{}, err
	} else if added {
		slog.InfoContext(ctx, "using private key file", "path", crypto.ImplicitPrivateKeyFile)
	}
	return cfg, nil
}

func (cfg *Config) decode(ctx context.Context, root ast.Node) error {
	if err := envsubst.Apply(root); err != nil {
		return fmt.Errorf("environment placeholders: %w", err)
	}
	if !hasLegacyLayout(root) {
		if err := yaml.NodeToValue(root, cfg, yaml.UseJSONUnmarshaler()); err != nil {
			return withoutSource(err)
		}
		return nil
	}
	legacyConfig, err := legacy.Decode(root)
	if err != nil {
		return fmt.Errorf("legacy layout: %w", withoutSource(err))
	}
	slog.WarnContext(ctx, "the config has a legacy layout, move it to the layout that the README describes")
	return cfg.applyLegacy(ctx, legacyConfig)
}

// hasLegacyLayout decides by the top-level keys that only one layout knows. Both layouts ignore unknown keys, so a
// config with keys of both layouts has the new one.
func hasLegacyLayout(root ast.Node) bool {
	var topLevel map[string]any
	if yaml.NodeToValue(root, &topLevel) != nil {
		return false
	}
	newKeys, legacyKeys := yamlKeys(reflect.TypeFor[Config]()), yamlKeys(reflect.TypeFor[legacy.Config]())
	legacyOnly := false
	for key := range topLevel {
		switch {
		case newKeys[key] && !legacyKeys[key]:
			return false
		case legacyKeys[key] && !newKeys[key]:
			legacyOnly = true
		}
	}
	return legacyOnly
}

func yamlKeys(structType reflect.Type) map[string]bool {
	keys := map[string]bool{}
	for field := range structType.Fields() {
		name, options, _ := strings.Cut(field.Tag.Get("yaml"), ",")
		switch {
		case options == "inline":
			maps.Copy(keys, yamlKeys(field.Type))
		case name != "" && name != "-":
			keys[name] = true
		}
	}
	return keys
}

// withoutSource drops the excerpt of the config file from a yaml error, as the file holds the private key and the API secret.
func withoutSource(err error) error {
	return errors.New(yaml.FormatError(err, false, false))
}
