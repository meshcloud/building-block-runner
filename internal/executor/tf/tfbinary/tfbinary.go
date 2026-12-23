package tfbinary

import (
	"context"
	_ "embed"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/go-version"
	"github.com/hashicorp/hc-install/product"
	"github.com/hashicorp/hc-install/releases"
	"github.com/opentofu/tofudl"
)

const tofuBinaryName = "tofu"

var lastTerraformVersion = version.Must(version.NewVersion("1.5.5"))

//go:embed hashicorp-public-key.asc
var hashicorpSecurityArmoredPublicKey string

// download is replaced in tests.
var download = downloadRelease

// localTofu is the tofu on PATH, such as the one of the tf image. Its zero value matches no version.
type localTofu struct {
	path    string
	version *version.Version
}

func findLocalTofu(ctx context.Context) localTofu {
	cmd := exec.CommandContext(ctx, tofuBinaryName, "version", "-json") // NOSONAR: the image puts tofu on PATH
	output, err := cmd.Output()
	if err != nil {
		return localTofu{}
	}
	var tofuVersion struct {
		TerraformVersion string `json:"terraform_version"`
	}
	if json.Unmarshal(output, &tofuVersion) != nil {
		return localTofu{}
	}
	ver, err := version.NewVersion(tofuVersion.TerraformVersion)
	if err != nil {
		return localTofu{}
	}
	return localTofu{path: cmd.Path, version: ver}
}

func (t localTofu) satisfies(constraints version.Constraints) bool {
	return t.version != nil && t.version.GreaterThan(lastTerraformVersion) && constraints.Check(t.version)
}

// Binary is the tofu or terraform binary a run uses.
type Binary struct {
	Path    string
	Version *version.Version
}

// Resolve resolves terraformVersion, an exact version or a constraint for OpenTofu, to the tofu on PATH or to a binary
// that it downloads to binDir. It lists the OpenTofu releases only for a constraint that the tofu on PATH does not satisfy.
func Resolve(ctx context.Context, binDir, terraformVersion string) (Binary, error) {
	_, constraints, err := parseTerraformVersion(terraformVersion)
	if err != nil {
		return Binary{}, err
	}
	if err = os.MkdirAll(binDir, 0o700); err != nil {
		return Binary{}, err
	}
	execPath := filepath.Join(binDir, tofuBinaryName)
	if tofu := findLocalTofu(ctx); tofu.satisfies(constraints) {
		slog.DebugContext(ctx, "using the tofu on PATH", "terraformVersion", terraformVersion, "version", tofu.version.Original(), "path", tofu.path)
		if err = os.Symlink(tofu.path, execPath); err != nil {
			return Binary{}, err
		}
		return Binary{Path: execPath, Version: tofu.version}, linkTerraformToTofu(binDir)
	}
	started := time.Now()
	binaryName, ver, err := download(ctx, terraformVersion, binDir)
	if err != nil {
		return Binary{}, fmt.Errorf("download tf %s: %w", terraformVersion, err)
	}
	execPath = filepath.Join(binDir, binaryName)
	if binaryName == tofuBinaryName {
		if err = linkTerraformToTofu(binDir); err != nil {
			return Binary{}, err
		}
	}
	slog.DebugContext(ctx, "installed the tf binary", "terraformVersion", terraformVersion, "version", ver.Original(), "path", execPath, "duration", time.Since(started))
	return Binary{Path: execPath, Version: ver}, nil
}

// linkTerraformToTofu serves legacy pre-run scripts that call terraform; binDir comes first on their PATH.
func linkTerraformToTofu(binDir string) error {
	err := os.Symlink(tofuBinaryName, filepath.Join(binDir, product.Terraform.BinaryName()))
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	return err
}

// parseTerraformVersion returns the constraints a binary must satisfy, and the version itself when terraformVersion is
// an exact one. Only an exact version selects Terraform 1.5.5 or older.
func parseTerraformVersion(terraformVersion string) (*version.Version, version.Constraints, error) {
	if exact, err := version.NewVersion(terraformVersion); err == nil {
		constraints, err := version.NewConstraint(exact.Original())
		return exact, constraints, err
	}
	constraints, err := version.NewConstraint(terraformVersion)
	if err != nil {
		return nil, nil, fmt.Errorf("terraformVersion %q is neither a version nor a version constraint", terraformVersion)
	}
	if allowsTerraform(constraints) {
		return nil, nil, fmt.Errorf("terraformVersion %q allows Terraform 1.5.5 or older; a constraint selects OpenTofu only, so give Terraform as an exact version", terraformVersion)
	}
	return nil, constraints, nil
}

// allowsTerraform probes 0.0.0, 1.5.5 and each bound of the constraints. A constraint that allows Terraform only between
// two bounds allows no OpenTofu either, so its run fails when no release satisfies it.
func allowsTerraform(constraints version.Constraints) bool {
	probes := []*version.Version{version.Must(version.NewVersion("0.0.0")), lastTerraformVersion}
	for _, c := range constraints {
		if v, err := version.NewVersion(strings.TrimLeft(c.String(), "=!<>~ ")); err == nil {
			probes = append(probes, v)
		}
	}
	return slices.ContainsFunc(probes, func(v *version.Version) bool {
		return !v.GreaterThan(lastTerraformVersion) && constraints.Check(v)
	})
}

func newestMatching(versions []*version.Version, constraints version.Constraints) *version.Version {
	var newest *version.Version
	for _, v := range versions {
		if constraints.Check(v) && (newest == nil || v.GreaterThan(newest)) {
			newest = v
		}
	}
	return newest
}

func downloadRelease(ctx context.Context, verConstraint, dir string) (string, *version.Version, error) {
	exact, constraints, err := parseTerraformVersion(verConstraint)
	if err != nil {
		return "", nil, err
	}
	if exact != nil && !exact.GreaterThan(lastTerraformVersion) {
		return downloadTerraform(ctx, exact, dir)
	}
	tofuReleases, err := tofudl.New()
	if err != nil {
		return "", nil, err
	}
	ver := exact
	if ver == nil {
		if ver, err = newestRelease(ctx, tofuReleases, constraints); err != nil {
			return "", nil, err
		}
		slog.DebugContext(ctx, "resolved the tofu version constraint", "constraint", verConstraint, "version", ver.Original())
	}
	binary, err := tofuReleases.Download(ctx, tofudl.DownloadOptVersion(tofudl.Version(ver.Original())))
	if err != nil {
		return "", nil, err
	}
	if err := os.WriteFile(filepath.Join(dir, tofuBinaryName), binary, 0o700); err != nil {
		return "", nil, err
	}
	return tofuBinaryName, ver, nil
}

func newestRelease(ctx context.Context, releases tofudl.Downloader, constraints version.Constraints) (*version.Version, error) {
	stable, err := releases.ListVersions(ctx, tofudl.ListVersionOptMinimumStability(tofudl.StabilityStable))
	if err != nil {
		return nil, fmt.Errorf("list the OpenTofu releases: %w", err)
	}
	var versions []*version.Version
	for _, release := range stable {
		if v, err := version.NewVersion(string(release.ID)); err == nil {
			versions = append(versions, v)
		}
	}
	if v := newestMatching(versions, constraints); v != nil {
		return v, nil
	}
	return nil, errors.New("no OpenTofu release satisfies it")
}

func downloadTerraform(ctx context.Context, ver *version.Version, dir string) (string, *version.Version, error) {
	ev := &releases.ExactVersion{
		Product:          product.Terraform,
		Version:          ver,
		InstallDir:       dir,
		ArmoredPublicKey: hashicorpSecurityArmoredPublicKey,
	}
	if _, err := ev.Install(ctx); err != nil {
		return "", nil, err
	}
	return product.Terraform.BinaryName(), ver, nil
}
