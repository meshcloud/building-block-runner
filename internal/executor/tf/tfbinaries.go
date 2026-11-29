package tf

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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

type Binaries struct {
	download func(ctx context.Context, verConstraint, dir string) (binaryName string, ver *version.Version, err error)
}

// localTofu is the tofu on PATH, such as the one of the tf image. Its zero value matches no version.
type localTofu struct {
	path    string
	version *version.Version
}

func NewBinaries(downloaderOptions ...tofudl.ConfigOpt) (Binaries, error) {
	releases, err := tofudl.New(downloaderOptions...)
	if err != nil {
		return Binaries{}, err
	}
	download := func(ctx context.Context, verConstraint, dir string) (string, *version.Version, error) {
		return downloadRelease(ctx, releases, verConstraint, dir)
	}
	return Binaries{download: download}, nil
}

func findTofu(ctx context.Context) localTofu {
	cmd := exec.CommandContext(ctx, tofuBinaryName, "version", "-json")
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

func (b Binary) IsTofu() bool {
	return b.Version != nil && b.Version.GreaterThan(lastTerraformVersion)
}

// Resolve resolves terraformVersion, an exact version or a constraint for OpenTofu, to the tofu on PATH or to a binary
// that it downloads to binDir.
func (bin Binaries) Resolve(ctx context.Context, binDir, terraformVersion string) (Binary, error) {
	_, constraints, err := parseTerraformVersion(terraformVersion)
	if err != nil {
		return Binary{}, err
	}
	if err = os.MkdirAll(binDir, 0o700); err != nil {
		return Binary{}, err
	}
	execPath := filepath.Join(binDir, tofuBinaryName)
	if tofu := findTofu(ctx); tofu.satisfies(constraints) {
		slog.InfoContext(ctx, "using the tofu on PATH", "terraformVersion", terraformVersion, "version", tofu.version.Original(), "path", tofu.path)
		if err = os.Symlink(tofu.path, execPath); err != nil {
			return Binary{}, err
		}
		return Binary{Path: execPath, Version: tofu.version}, linkTerraformToTofu(binDir)
	}
	started := time.Now()
	binaryName, ver, err := bin.download(ctx, terraformVersion, binDir)
	if err != nil {
		return Binary{}, fmt.Errorf("download tf %s: %w", terraformVersion, err)
	}
	execPath = filepath.Join(binDir, binaryName)
	if binaryName == tofuBinaryName {
		if err = linkTerraformToTofu(binDir); err != nil {
			return Binary{}, err
		}
	}
	slog.InfoContext(ctx, "installed the tf binary", "terraformVersion", terraformVersion, "version", ver.Original(), "path", execPath, "duration", time.Since(started))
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

// allowsTerraform probes the versions around each bound of the constraints, where the oldest allowed version lies.
func allowsTerraform(constraints version.Constraints) bool {
	probes := []*version.Version{version.Must(version.NewVersion("0.0.0")), lastTerraformVersion}
	for _, c := range constraints {
		_, bound, _ := splitConstraint(c.String())
		if v, err := version.NewVersion(bound); err == nil {
			segments := v.Segments()
			next := version.Must(version.NewVersion(fmt.Sprintf("%d.%d.%d", segments[0], segments[1], segments[2]+1)))
			probes = append(probes, v, next)
		}
	}
	return slices.ContainsFunc(probes, func(v *version.Version) bool {
		return !v.GreaterThan(lastTerraformVersion) && constraints.Check(v)
	})
}

func splitConstraint(c string) (operator, bound string, ok bool) {
	for i, r := range c {
		if r >= '0' && r <= '9' {
			return c[:i], c[i:], true
		}
	}
	return c, "", false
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

func downloadRelease(ctx context.Context, releases tofudl.Downloader, verConstraint, dir string) (string, *version.Version, error) {
	exact, constraints, err := parseTerraformVersion(verConstraint)
	if err != nil {
		return "", nil, err
	}
	if exact != nil && !exact.GreaterThan(lastTerraformVersion) {
		return downloadTerraform(ctx, exact, dir)
	}
	ver := exact
	if ver == nil {
		if ver, err = newestRelease(ctx, releases, constraints); err != nil {
			return "", nil, err
		}
		slog.InfoContext(ctx, "resolved the tofu version constraint", "constraint", verConstraint, "version", ver.Original())
	}
	binary, err := releases.Download(ctx, tofudl.DownloadOptVersion(tofudl.Version(ver.Original())))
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
