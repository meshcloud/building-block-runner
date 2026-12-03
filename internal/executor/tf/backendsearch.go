package tf

import (
	"io/fs"

	"github.com/hashicorp/hcl/v2"
)

type BackendConfig struct {
	Type string
	File string
}

func FindBackendConfig(fsys fs.FS) (BackendConfig, bool, hcl.Diagnostics) {
	for srcFile, diags := range ParseTerraformConfig(fsys) {
		if diags.HasErrors() {
			return BackendConfig{}, false, diags
		}
		terraformBlocks, _, diags := srcFile.Body.PartialContent(&hcl.BodySchema{
			Blocks: []hcl.BlockHeaderSchema{{Type: "terraform"}},
		})
		if diags.HasErrors() {
			return BackendConfig{}, false, diags
		}
		for _, terraformBlock := range terraformBlocks.Blocks {
			backendBlocks, _, diags := terraformBlock.Body.PartialContent(&hcl.BodySchema{
				Blocks: []hcl.BlockHeaderSchema{{Type: "backend", LabelNames: []string{"type"}}},
			})
			if diags.HasErrors() {
				return BackendConfig{}, false, diags
			}
			if len(backendBlocks.Blocks) > 0 {
				return BackendConfig{Type: backendBlocks.Blocks[0].Labels[0], File: srcFile.Filename}, true, nil
			}
		}
	}
	return BackendConfig{}, false, nil
}
