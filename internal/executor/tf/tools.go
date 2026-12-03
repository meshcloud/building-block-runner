package tf

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/meshcloud/building-block-runner/v2/internal/usage"
)

// nixTools finds the Nix packages a run used: the packages whose lazy wrapper (containers/nix/lazy-tools.sh) the run
// called, and the packages the run added to the profile.
type nixTools struct {
	usedWrappers string
	manifest     string
	imageProfile []string
}

func imageNixTools(ctx context.Context) nixTools {
	home, _ := os.UserHomeDir()
	tools := nixTools{
		usedWrappers: "/opt/nix-tools/used",
		manifest:     filepath.Join(home, ".nix-profile", "manifest.json"),
	}
	profile, err := profilePackages(tools.manifest)
	if err != nil {
		slog.WarnContext(ctx, "reading the Nix profile of the image failed", "error", err)
	}
	tools.imageProfile = profile
	return tools
}

func (t nixTools) used(ctx context.Context) []usage.Tool {
	var used []usage.Tool
	entries, err := os.ReadDir(t.usedWrappers)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		slog.WarnContext(ctx, "listing the called Nix tool wrappers failed", "error", err)
	}
	for _, entry := range entries {
		used = append(used, usage.Tool{Name: entry.Name(), Source: usage.ToolSourceWrapper})
	}
	profile, err := profilePackages(t.manifest)
	if err != nil {
		slog.WarnContext(ctx, "reading the Nix profile failed", "error", err)
	}
	for _, name := range profile {
		if !slices.Contains(t.imageProfile, name) {
			used = append(used, usage.Tool{Name: name, Source: usage.ToolSourceProfile})
		}
	}
	return used
}

// profilePackages reads the element names of a profile manifest of version 3, the format since Nix 2.20.
func profilePackages(manifest string) ([]string, error) {
	content, err := os.ReadFile(manifest)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	var parsed struct {
		Elements map[string]jsontext.Value `json:"elements"`
	}
	if err := json.Unmarshal(content, &parsed); err != nil {
		return nil, err
	}
	return slices.Sorted(maps.Keys(parsed.Elements)), nil
}
