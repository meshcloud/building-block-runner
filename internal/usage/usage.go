// Package usage carries what a tf run used from the run's Job to the run-controller, through the termination message
// of the Job's container.
package usage

import (
	"encoding/json/v2"
	"os"
	"strings"
)

// maxBytes is the size of a termination message that Kubernetes keeps.
const maxBytes = 4096

const (
	ToolSourceWrapper = "wrapper"
	ToolSourceProfile = "profile"
)

type Record struct {
	// Providers maps the provider names of the lock file to their versions.
	Providers map[string]string `json:"providers,omitempty"`
	State     *State            `json:"state,omitzero"`
	Tools     []Tool            `json:"tools,omitempty"`
	Truncated bool              `json:"truncated,omitzero"`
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

// WriteFile drops the providers and tools of a record that exceeds maxBytes.
func (r Record) WriteFile(path string) error {
	encoded, err := json.Marshal(r)
	if err == nil && len(encoded) > maxBytes {
		encoded, err = json.Marshal(Record{State: r.State, Truncated: true})
	}
	if err != nil {
		return err
	}
	return os.WriteFile(path, encoded, 0o600)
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
