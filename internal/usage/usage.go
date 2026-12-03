// Package usage carries what a tf run used from the run's Job to the run-controller, through the termination message
// of the Job's container.
package usage

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
)

// MaxBytes is the size of a termination message that Kubernetes keeps.
const MaxBytes = 4096

const (
	BackendMeshStack = "meshstack"
	BackendNone      = "none"
	BackendUnknown   = "unknown"
)

const (
	// ToolSourceWrapper is a program of the image's lazy wrappers whose package the run fetched.
	ToolSourceWrapper = "wrapper"
	// ToolSourceProfile is a package that the run added to the Nix profile.
	ToolSourceProfile = "profile"
)

type Record struct {
	Mode         string `json:"mode"`
	PreRunScript bool   `json:"preRunScript"`
	Workspace    bool   `json:"workspace"`
	Backend      string `json:"backend"`
	// Providers maps the provider names of the lock file to their versions.
	Providers map[string]string `json:"providers,omitempty"`
	State     *State            `json:"state,omitzero"`
	Tools     []Tool            `json:"tools,omitempty"`
	// Truncated is set when providers or tools were dropped to fit MaxBytes.
	Truncated bool `json:"truncated,omitzero"`
}

type Tool struct {
	Name   string `json:"name"`
	Source string `json:"source"`
}

type State struct {
	Bytes        int    `json:"bytes"`
	Resources    int    `json:"resources"`
	MainProvider string `json:"mainProvider,omitempty"`
}

// Encode drops the last tool or the provider that sorts last, from the longer of both lists, until the record fits
// MaxBytes.
func (r Record) Encode() ([]byte, error) {
	fitted := r
	fitted.Providers = maps.Clone(r.Providers)
	fitted.Tools = slices.Clone(r.Tools)
	names := slices.Sorted(maps.Keys(fitted.Providers))
	for {
		encoded, err := json.Marshal(fitted, json.Deterministic(true))
		if err != nil || len(encoded) <= MaxBytes {
			return encoded, err
		}
		switch {
		case len(names) == 0 && len(fitted.Tools) == 0:
			return nil, fmt.Errorf("the usage record has %d bytes without providers and tools, more than %d", len(encoded), MaxBytes)
		case len(fitted.Tools) > len(names):
			fitted.Tools = fitted.Tools[:len(fitted.Tools)-1]
		default:
			delete(fitted.Providers, names[len(names)-1])
			names = names[:len(names)-1]
		}
		fitted.Truncated = true
	}
}

func (r Record) WriteFile(path string) error {
	encoded, err := r.Encode()
	if err != nil {
		return err
	}
	return os.WriteFile(path, encoded, 0o600)
}

func Parse(message string) (Record, error) {
	var record Record
	if err := json.Unmarshal([]byte(message), &record); err != nil {
		return Record{}, err
	}
	if record.Mode == "" {
		return Record{}, errors.New("the usage record has no mode")
	}
	return record, nil
}

// ProviderName drops the default registry hosts of OpenTofu and Terraform from a provider address.
func ProviderName(address string) string {
	for _, host := range []string{"registry.opentofu.org/", "registry.terraform.io/"} {
		if name, ok := strings.CutPrefix(address, host); ok {
			return name
		}
	}
	return address
}
