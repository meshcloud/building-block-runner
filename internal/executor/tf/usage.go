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
	// builtinProvider holds terraform_data, which a module uses beside its real provider.
	builtinProvider = "terraform.io/builtin/terraform"
)

func (tfcmd *GenericCmd) writeUsage(tf Facade) {
	path := os.Getenv(executor.EnvUsageFile)
	if path == "" {
		return
	}
	defer func() {
		if p := recover(); p != nil {
			slog.WarnContext(tfcmd.ctx, "collecting the usage record panicked", "panic", p)
		}
	}()
	if err := tfcmd.usageRecord(tf).WriteFile(path); err != nil {
		slog.WarnContext(tfcmd.ctx, "writing the usage record failed", "error", err)
	}
}

func (tfcmd *GenericCmd) usageRecord(tf Facade) usage.Record {
	record := usage.Record{
		Mode:         strings.ToLower(string(tfcmd.run.behavior)),
		PreRunScript: tfcmd.hasPreRunScript(),
		Workspace:    tfcmd.useWorkspaces,
		Backend:      tfcmd.backendType(),
		Tools:        tfcmd.nixTools.used(tfcmd.ctx),
	}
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

func (tfcmd *GenericCmd) backendType() string {
	if tfcmd.meshStackBackend {
		return usage.BackendMeshStack
	}
	backend, found, diags := FindBackendConfig(os.DirFS(tfcmd.moduleDir))
	switch {
	case diags.HasErrors():
		return usage.BackendUnknown
	case !found:
		return usage.BackendNone
	}
	return backend.Type
}

func lockedProviders(fsys fs.FS) (map[string]string, error) {
	content, err := fs.ReadFile(fsys, lockFileName)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]string{}, nil
	} else if err != nil {
		return nil, err
	}
	file, diags := hclsyntax.ParseConfig(content, lockFileName, hcl.InitialPos)
	if diags.HasErrors() {
		return nil, diags
	}
	var lock struct {
		Providers []struct {
			Address string   `hcl:"address,label"`
			Version string   `hcl:"version,optional"`
			Rest    hcl.Body `hcl:",remain"`
		} `hcl:"provider,block"`
		Rest hcl.Body `hcl:",remain"`
	}
	if diags := gohcl.DecodeBody(file.Body, nil, &lock); diags.HasErrors() {
		return nil, diags
	}
	providers := make(map[string]string, len(lock.Providers))
	for _, provider := range lock.Providers {
		providers[usage.ProviderName(provider.Address)] = provider.Version
	}
	return providers, nil
}

func (tfcmd *GenericCmd) stateUsage(tf Facade) (*usage.State, error) {
	// The state holds the customer's secrets, which must not reach the step log.
	tf.SetStdout(io.Discard)
	tf.SetStderr(io.Discard)
	ctx, cancel := context.WithTimeout(tfcmd.ctx, usageStatePullTimeout)
	defer cancel()
	state, err := tf.StatePull(ctx)
	if err != nil {
		return nil, err
	}
	return measureState([]byte(state))
}

func measureState(state []byte) (*usage.State, error) {
	measured := &usage.State{Bytes: len(state)}
	if strings.TrimSpace(string(state)) == "" {
		return measured, nil
	}
	var parsed struct {
		Resources []struct {
			Mode      string     `json:"mode"`
			Provider  string     `json:"provider"`
			Instances []struct{} `json:"instances"`
		} `json:"resources"`
	}
	if err := json.Unmarshal(state, &parsed); err != nil {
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
