package tf

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-exec/tfexec"
	"github.com/meshcloud/meshstack-cli/client"
)

var (
	errLockFileChanged       = errors.New("init changed the dependency lock file " + lockFileName)
	errLockFileWithoutHashes = errors.New("the dependency lock file " + lockFileName + " records a provider without hashes")
)

func (tfcmd *GenericCmd) tool() string {
	return filepath.Base(tfcmd.binary.Path)
}

func (tfcmd *GenericCmd) lockFileFix(verb string) string {
	fix := fmt.Sprintf("%s the lock file in the building block folder with\n  %s providers lock -platform=linux_amd64 -platform=linux_arm64 -platform=darwin_arm64\nand commit it.", verb, tfcmd.tool())
	if tfcmd.tool() == "tofu" {
		fix += " A lock file written by HashiCorp Terraform records registry.terraform.io and does not match the providers that OpenTofu takes from registry.opentofu.org."
	}
	return fix
}

// checkLockFileSource runs before the inputs are written, so the lock file it finds comes from the repository.
func (tfcmd *GenericCmd) checkLockFileSource() error {
	if !tfcmd.run.implementation().EnforceLockFile {
		return nil
	}
	var problem string
	if slices.ContainsFunc(tfcmd.run.Spec.BuildingBlock.Spec.Inputs, func(input client.MeshBuildingBlockRunInput) bool {
		return input.Type == client.MeshBuildingBlockIOTypeFile && filepath.Clean(input.Key) == lockFileName
	}) {
		problem = fmt.Sprintf("The building block definition enforces the dependency lock file, so the file input %s must not replace the one of the repository.", lockFileName)
	} else if _, err := os.Stat(filepath.Join(tfcmd.moduleDir, lockFileName)); errors.Is(err, fs.ErrNotExist) {
		problem = fmt.Sprintf("The building block definition enforces the dependency lock file, but the building block folder of the repository has no %s. %s", lockFileName, tfcmd.lockFileFix("Generate"))
	} else if err != nil {
		return err
	}
	if problem == "" {
		return nil
	}
	tfcmd.steps.sources.UserLogf("%s", problem)
	return errors.New(problem)
}

func (tfcmd *GenericCmd) initWithLockFile(ctx context.Context, tf Facade) error {
	moduleDir := os.DirFS(tfcmd.moduleDir)
	before, err := readLockFile(moduleDir)
	if err != nil {
		return fmt.Errorf("read %s: %w", lockFileName, err)
	}
	var withoutHashes []string
	for _, address := range slices.Sorted(maps.Keys(before)) {
		if len(before[address].Hashes) == 0 {
			withoutHashes = append(withoutHashes, address)
		}
	}
	// init fills in the hashes of such a provider from the registry, so they would check nothing.
	if len(withoutHashes) > 0 {
		tfcmd.steps.initTf.UserLogf("The dependency lock file %s, which the building block definition enforces, records no hashes for\n  %s\n%s",
			lockFileName, strings.Join(withoutHashes, "\n  "), tfcmd.lockFileFix("Regenerate"))
		return errLockFileWithoutHashes
	}
	if err = tf.Init(ctx, tfexec.Upgrade(false)); err != nil {
		return timedOut(ctx, "tf init", err)
	}
	after, err := readLockFile(moduleDir)
	if err != nil {
		return fmt.Errorf("read %s after init: %w", lockFileName, err)
	}
	changes := lockFileChanges(before, after)
	if len(changes) == 0 {
		return nil
	}
	tfcmd.steps.initTf.UserLogf("%s init changed the dependency lock file %s, which the building block definition enforces:\n  %s\n%s",
		tfcmd.tool(), lockFileName, strings.Join(changes, "\n  "), tfcmd.lockFileFix("Regenerate"))
	return errLockFileChanged
}

// lockFileChanges ignores hashes, which init appends for the platform it runs on.
func lockFileChanges(before, after map[string]lockedProvider) []string {
	var changes []string
	for _, address := range slices.Sorted(maps.Keys(before)) {
		locked := before[address]
		resolved, found := after[address]
		switch {
		case !found:
			changes = append(changes, fmt.Sprintf("removed %s %s", address, locked.Version))
		case resolved.Version != locked.Version:
			changes = append(changes, fmt.Sprintf("changed %s from %s to %s", address, locked.Version, resolved.Version))
		case !sameConstraints(locked.Constraints, resolved.Constraints):
			changes = append(changes, fmt.Sprintf("changed the constraints of %s from %q to %q", address, locked.Constraints, resolved.Constraints))
		}
	}
	for _, address := range slices.Sorted(maps.Keys(after)) {
		if _, found := before[address]; !found {
			changes = append(changes, fmt.Sprintf("added %s %s", address, after[address].Version))
		}
	}
	return changes
}

// sameConstraints ignores the order and spacing that tf versions may write differently.
func sameConstraints(a, b string) bool {
	return sanitizedConstraints(a) == sanitizedConstraints(b)
}

func sanitizedConstraints(constraints string) string {
	parts := strings.Split(constraints, ",")
	for i, part := range parts {
		parts[i] = strings.Join(strings.Fields(part), "")
	}
	slices.Sort(parts)
	return strings.Join(parts, ",")
}
