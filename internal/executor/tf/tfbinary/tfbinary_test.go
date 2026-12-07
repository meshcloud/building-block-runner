package tfbinary

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/hashicorp/go-version"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func skipUnlessAcc(t *testing.T) {
	t.Helper()
	if os.Getenv("BUILDING_BLOCK_RUNNER_TEST_ACC") != "1" {
		t.Skip("acceptance tests are off. Run them with BUILDING_BLOCK_RUNNER_TEST_ACC=1 go test ./internal/executor/tf/tfbinary/ -run TestAcc")
	}
}

func TestAccResolve(t *testing.T) {
	skipUnlessAcc(t)
	t.Setenv("PATH", t.TempDir())

	for _, ver := range []string{"1.3.7", "1.5.5"} {
		t.Run("installs terraform "+ver, func(t *testing.T) {
			binDir := t.TempDir()

			tf, err := Resolve(t.Context(), binDir, ver)

			require.NoError(t, err)
			assert.Equal(t, filepath.Join(binDir, "terraform"), tf.Path)
		})
	}

	t.Run("downloads an exact opentofu version", func(t *testing.T) {
		binDir := t.TempDir()

		tf, err := Resolve(t.Context(), binDir, "1.11.0")

		require.NoError(t, err)
		assert.Equal(t, filepath.Join(binDir, "tofu"), tf.Path)
		assert.ElementsMatch(t, []string{"terraform", "tofu"}, dirEntries(t, binDir))
	})

	t.Run("resolves a constraint against the release list", func(t *testing.T) {
		tf, err := Resolve(t.Context(), t.TempDir(), "~> 1.10.0")

		require.NoError(t, err)
		assert.True(t, version.MustConstraints(version.NewConstraint("~> 1.10.0")).Check(tf.Version), tf.Version)
	})
}

func Test_parseTerraformVersion_ConstraintAllowingTerraform_IsRejected(t *testing.T) {
	for _, constraint := range []string{">= 1.0", "< 1.6", "~> 1.5", "!= 1.6.0", "> 1.5.4", ">= 1.5.5, < 2.0.0", "~> 0.14"} {
		t.Run(constraint, func(t *testing.T) {
			_, _, err := parseTerraformVersion(constraint)
			assert.ErrorContains(t, err, "allows Terraform 1.5.5 or older")
		})
	}
}

func Test_parseTerraformVersion_ConstraintNotAllowingTerraform_IsAccepted(t *testing.T) {
	for _, constraint := range []string{">= 1.6", "~> 1.10", "> 1.5.5", ">= 1.6.0, < 2.0.0", "~> 1.6.0"} {
		t.Run(constraint, func(t *testing.T) {
			exact, constraints, err := parseTerraformVersion(constraint)
			require.NoError(t, err)
			assert.Nil(t, exact)
			assert.Equal(t, constraint, constraints.String())
		})
	}
}

func Test_parseTerraformVersion_ExactVersion_IsAcceptedForTerraformAndTofu(t *testing.T) {
	for _, ver := range []string{"1.3.7", "1.5.5", "1.11.0"} {
		t.Run(ver, func(t *testing.T) {
			exact, constraints, err := parseTerraformVersion(ver)
			require.NoError(t, err)
			assert.Equal(t, ver, exact.Original())
			assert.True(t, constraints.Check(exact))
		})
	}
}

func Test_parseTerraformVersion_NeitherVersionNorConstraint_IsRejected(t *testing.T) {
	_, _, err := parseTerraformVersion("latest")

	assert.EqualError(t, err, `terraformVersion "latest" is neither a version nor a version constraint`)
}

func Test_newestMatching(t *testing.T) {
	versions := []*version.Version{version.Must(version.NewVersion("1.10.6")), version.Must(version.NewVersion("1.11.2")), version.Must(version.NewVersion("1.10.7"))}

	assert.Equal(t, "1.10.7", newestMatching(versions, version.MustConstraints(version.NewConstraint("~> 1.10.0"))).Original())
	assert.Equal(t, "1.11.2", newestMatching(versions, version.MustConstraints(version.NewConstraint(">= 1.10"))).Original())
	assert.Nil(t, newestMatching(versions, version.MustConstraints(version.NewConstraint(">= 1.12"))))
}

func Test_findTofu(t *testing.T) {
	t.Run("reads the version of the tofu on PATH", func(t *testing.T) {
		tofu := fakeTofuOnPath(t, `{"terraform_version": "1.12.3", "platform": "linux_amd64"}`)

		found := findLocalTofu(t.Context())

		assert.Equal(t, tofu, found.path)
		assert.Equal(t, "1.12.3", found.version.Original())
	})

	t.Run("finds nothing without tofu on PATH", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())

		assert.Equal(t, localTofu{}, findLocalTofu(t.Context()))
	})

	t.Run("finds nothing when the version is unreadable", func(t *testing.T) {
		fakeTofuOnPath(t, "OpenTofu v1.12.3")

		assert.Equal(t, localTofu{}, findLocalTofu(t.Context()))
	})
}

func fakeTofuOnPath(t *testing.T, versionOutput string) string {
	t.Helper()
	dir := t.TempDir()
	tofu := filepath.Join(dir, "tofu")
	require.NoError(t, os.WriteFile(tofu, []byte("#!/bin/sh\necho '"+versionOutput+"'\n"), 0o700))
	t.Setenv("PATH", dir)
	return tofu
}

const tofu1112Version = `{"terraform_version": "1.11.2"}`

func Test_Resolve_TofuOnPathThatFits_IsUsedWithoutDownload(t *testing.T) {
	tofu := fakeTofuOnPath(t, tofu1112Version)
	fakeDownload(t, func(context.Context, string, string) (string, *version.Version, error) {
		t.Error("download must not be called")
		return "", nil, nil
	})
	for _, terraformVersion := range []string{"1.11.2", "~> 1.11.0", ">= 1.10"} {
		t.Run(terraformVersion, func(t *testing.T) {
			binDir := t.TempDir()

			binary, err := Resolve(t.Context(), binDir, terraformVersion)

			require.NoError(t, err)
			assert.Equal(t, "1.11.2", binary.Version.Original())
			assert.Equal(t, filepath.Join(binDir, "tofu"), binary.Path)
			assertLink(t, tofu, binary.Path)
			assertLink(t, "tofu", filepath.Join(binDir, "terraform"))
		})
	}
}

func Test_Resolve_WithoutFittingTofuOnPath_DownloadsTheOriginalVersionOrConstraint(t *testing.T) {
	for name, tofuVersion := range map[string]string{"tofu 1.11.2 on PATH": tofu1112Version, "no tofu on PATH": ""} {
		for terraformVersion, resolved := range map[string]string{"1.11.1": "1.11.1", ">= 1.12": "1.13.0", "~> 1.12.0": "1.12.2"} {
			t.Run(name+" "+terraformVersion, func(t *testing.T) {
				if tofuVersion == "" {
					t.Setenv("PATH", t.TempDir())
				} else {
					fakeTofuOnPath(t, tofuVersion)
				}
				var requested []string
				fakeDownload(t, func(_ context.Context, verConstraint, dir string) (string, *version.Version, error) {
					requested = append(requested, verConstraint)
					return "tofu", version.Must(version.NewVersion(resolved)), os.WriteFile(filepath.Join(dir, "tofu"), nil, 0o600)
				})
				binDir := t.TempDir()

				binary, err := Resolve(t.Context(), binDir, terraformVersion)

				require.NoError(t, err)
				assert.Equal(t, []string{terraformVersion}, requested)
				assert.Equal(t, resolved, binary.Version.Original())
				assert.Equal(t, filepath.Join(binDir, "tofu"), binary.Path)
				assertLink(t, "tofu", filepath.Join(binDir, "terraform"))
			})
		}
	}
}

func fakeDownload(t *testing.T, fake func(ctx context.Context, verConstraint, dir string) (string, *version.Version, error)) {
	t.Helper()
	original := download
	download = fake
	t.Cleanup(func() { download = original })
}

func assertLink(t *testing.T, want, link string) {
	t.Helper()
	target, err := os.Readlink(link)
	require.NoError(t, err)
	assert.Equal(t, want, target)
}

func Test_Resolve_FailedDownload_IsAnError(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	fakeDownload(t, func(context.Context, string, string) (string, *version.Version, error) {
		return "", nil, errors.New("connection reset")
	})

	_, err := Resolve(t.Context(), t.TempDir(), "1.5.4")

	require.EqualError(t, err, "download tf 1.5.4: connection reset")
}

func dirEntries(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}
