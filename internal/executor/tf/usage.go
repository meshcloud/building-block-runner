package tf

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/gohcl"
	"github.com/hashicorp/hcl/v2/hclsyntax"

	"github.com/meshcloud/building-block-runner/v2/internal/executor"
	"github.com/meshcloud/building-block-runner/v2/internal/usage"
)

const (
	lockFileName          = ".terraform.lock.hcl"
	usageStatePullTimeout = 2 * time.Minute
	// builtinProvider provides terraform_data, which a module uses beside its real provider.
	builtinProvider = "terraform.io/builtin/terraform"
)

func (tfcmd *GenericCmd) writeUsage(tf Facade) {
	path := os.Getenv(executor.EnvUsageFile)
	if path == "" {
		return
	}
	if err := tfcmd.usageRecord(tf).WriteFile(path); err != nil {
		slog.WarnContext(tfcmd.ctx, "writing the usage record failed", "error", err)
	}
}

func (tfcmd *GenericCmd) usageRecord(tf Facade) usage.Record {
	record := usage.Record{Tools: tfcmd.nixTools.used(tfcmd.ctx)}
	if !tfcmd.initialized {
		return record
	}
	providers, err := lockedProviders(os.DirFS(tfcmd.moduleDir))
	if err != nil {
		slog.WarnContext(tfcmd.ctx, "reading the providers of the lock file failed", "error", err)
	}
	record.Providers = providers
	// A destroy leaves no state to measure, and it deletes the workspace.
	if tfcmd.run.behavior == behaviorDestroy {
		return record
	}
	state, err := tfcmd.stateUsage(tf)
	if err != nil {
		slog.WarnContext(tfcmd.ctx, "measuring the state failed", "error", err)
	}
	record.State = state
	return record
}

func lockedProviders(fsys fs.FS) (map[string]string, error) {
	lock, err := readLockFile(fsys)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]string{}, nil
	} else if err != nil {
		return nil, err
	}
	providers := make(map[string]string, len(lock))
	for address, provider := range lock {
		providers[usage.ProviderName(address)] = provider.Version
	}
	return providers, nil
}

type lockedProvider struct {
	Version     string
	Constraints string
	Hashes      []string
}

// readLockFile maps the full address of each provider, so a registry.terraform.io entry differs from a registry.opentofu.org one.
func readLockFile(fsys fs.FS) (map[string]lockedProvider, error) {
	content, err := fs.ReadFile(fsys, lockFileName)
	if err != nil {
		return nil, err
	}
	file, diags := hclsyntax.ParseConfig(content, lockFileName, hcl.InitialPos)
	if diags.HasErrors() {
		return nil, diags
	}
	var lock struct {
		Providers []struct {
			Address     string   `hcl:"address,label"`
			Version     string   `hcl:"version,optional"`
			Constraints string   `hcl:"constraints,optional"`
			Hashes      []string `hcl:"hashes,optional"`
			Rest        hcl.Body `hcl:",remain"`
		} `hcl:"provider,block"`
		Rest hcl.Body `hcl:",remain"`
	}
	if diags := gohcl.DecodeBody(file.Body, nil, &lock); diags.HasErrors() {
		return nil, diags
	}
	providers := make(map[string]lockedProvider, len(lock.Providers))
	for _, provider := range lock.Providers {
		providers[provider.Address] = lockedProvider{Version: provider.Version, Constraints: provider.Constraints, Hashes: provider.Hashes}
	}
	return providers, nil
}

func (tfcmd *GenericCmd) stateUsage(tf Facade) (*usage.State, error) {
	// The state contains the customer's secrets, which must not reach the step log.
	tf.SetStdout(io.Discard)
	tf.SetStderr(io.Discard)
	ctx, cancel := context.WithTimeout(tfcmd.ctx, usageStatePullTimeout)
	defer cancel()
	state, err := tf.StatePull(ctx)
	if err != nil {
		return nil, err
	}
	measured := &usage.State{Bytes: len(state)}
	if strings.TrimSpace(state) == "" {
		return measured, nil
	}
	var parsed struct {
		Resources []struct {
			Mode      string     `json:"mode"`
			Provider  string     `json:"provider"`
			Instances []struct{} `json:"instances"`
		} `json:"resources"`
	}
	if err := json.Unmarshal([]byte(state), &parsed); err != nil {
		return measured, fmt.Errorf("parse the state: %w", err)
	}
	byProvider := map[string]int{}
	for _, resource := range parsed.Resources {
		if resource.Mode != "managed" {
			continue
		}
		byProvider[stateProviderName(resource.Provider)] += len(resource.Instances)
		measured.Resources += len(resource.Instances)
	}
	for _, provider := range slices.Sorted(maps.Keys(byProvider)) {
		if provider != builtinProvider && byProvider[provider] > byProvider[measured.MainProvider] {
			measured.MainProvider = provider
		}
	}
	return measured, nil
}

// stateProviderName takes the address out of a provider reference such as provider["registry.opentofu.org/hashicorp/aws"].west.
func stateProviderName(reference string) string {
	_, address, found := strings.Cut(reference, `["`)
	address, _, closed := strings.Cut(address, `"]`)
	if !found || !closed {
		return reference
	}
	return usage.ProviderName(address)
}
