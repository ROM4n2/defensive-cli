package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// PrepareGoImpactModule copies only bounded regular manifests to a private
// scratch modfile, so go list cannot rewrite repository go.mod/go.sum.
func PrepareGoImpactModule(root, scratch string) bool {
	dir, err := os.OpenRoot(root)
	if err != nil {
		return false
	}
	defer dir.Close()
	if markerPresent(dir, "go.work") {
		return false
	}
	if markerPresent(dir, ConfigFileName) {
		if _, ok := readInspectManifest(dir, ConfigFileName); !ok {
			return false
		}
		cfg, err := Load(root)
		if err != nil || (!slices.Equal(cfg.TestCommand, []string{"go", "test", "./..."}) && !slices.Equal(cfg.TestCommand, []string{"go", "test", "-count=1", "./..."})) {
			return false
		}
	}
	mod, ok := readInspectManifest(dir, "go.mod")
	if !ok || !hasGoModuleDirective(mod) {
		return false
	}
	// A replacement can depend on arbitrary external paths. Do not reinterpret
	// relative replacements against a temporary modfile in a shadow probe.
	for _, line := range strings.Split(string(mod), "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 && fields[0] == "replace" {
			return false
		}
	}
	if err := os.WriteFile(filepath.Join(scratch, "go.mod"), mod, 0600); err != nil {
		return false
	}
	if markerPresent(dir, "go.sum") {
		sum, ok := readInspectManifest(dir, "go.sum")
		if !ok || os.WriteFile(filepath.Join(scratch, "go.sum"), sum, 0600) != nil {
			return false
		}
	}
	return true
}
