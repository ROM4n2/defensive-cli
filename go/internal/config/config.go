// Package config owns configuration defaults, supported project-slice admission and
// test-command detection. It is infrastructure: no upper-layer imports.
package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	MaxFiles            = 30
	MaxChangedLines     = 900
	MaxStopFailures     = 3
	PR1CoverageGapLabel = "Go PR1 coverage gaps"
)

var ProtectedPaths = []string{
	".github/workflows/**",
	".dfs.toml",
	".githooks/**",
	".git/hooks/**",
}

var SkipMarkers = []string{
	"pytest.mark.skip",
	"pytest.mark.skipif",
	"@unittest.skip",
	"unittest.skip(",
	"t.Skip(",
	"t.SkipNow(",
	"it.skip(",
	"describe.skip(",
	"@Disabled",
}

var rootMarkers = []string{
	"pyproject.toml",
	"setup.py",
	"setup.cfg",
	"pytest.ini",
	"tox.ini",
}

var nestedManifests = []string{
	".dfs.toml",
	"go.mod",
	"package.json",
	"pyproject.toml",
	"setup.py",
	"setup.cfg",
	"pytest.ini",
	"tox.ini",
}

var skippedDirs = map[string]bool{
	".git": true, ".venv": true, "venv": true, "env": true, "node_modules": true,
	"vendor": true, "__pycache__": true, ".pytest_cache": true, "dist": true,
	"build": true, "testdata": true, "fixtures": true, "__fixtures__": true,
	"tests": true, "test": true, ".dfs": true, ".worktrees": true,
}

// CoverageGaps is the single list of cap gaps surfaced by unsupported-input blocks.
var CoverageGaps = []string{
	".dfs.toml config",
	"Go engine",
	"Node engine",
	"flat pytest layout without root marker",
	"nested manifests",
	"other check modes/flags",
	"independent acceptance",
	"install and handoff",
}

type UnsupportedError struct {
	Input string
}

func (e *UnsupportedError) Error() string {
	return fmt.Sprintf("unsupported input %s (not covered in %s: %s)", e.Input, PR1CoverageGapLabel, GapSummary())
}

func GapSummary() string {
	return strings.Join(CoverageGaps, ", ")
}

func UnsupportedCommand(subject string) string {
	return fmt.Sprintf("unsupported command %s (not covered in %s: %s)", subject, PR1CoverageGapLabel, GapSummary())
}

const CoverageGapAction = "use dfs-cli v4.5.0 until the listed coverage gaps are implemented."

// Config is the effective PR1 configuration: defaults only, no .dfs.toml decoding yet.
type Config struct {
	Root            string
	TestCommand     []string
	ProtectedPaths  []string
	SkipMarkers     []string
	MaxFiles        int
	MaxChangedLines int
	MaxStopFailures int
}

func Defaults(root string, command []string) Config {
	return Config{
		Root:            root,
		TestCommand:     command,
		ProtectedPaths:  append([]string(nil), ProtectedPaths...),
		SkipMarkers:     append([]string(nil), SkipMarkers...),
		MaxFiles:        MaxFiles,
		MaxChangedLines: MaxChangedLines,
		MaxStopFailures: MaxStopFailures,
	}
}

// Load admits only a standard root-marked pytest slice and rejects every wider input
// with a concrete gap instead of guessing.
func Load(root string) (Config, error) {
	for _, name := range []string{".dfs.toml", "go.mod", "package.json"} {
		if pathExists(filepath.Join(root, name)) {
			return Config{}, &UnsupportedError{Input: name}
		}
	}
	nested, scanErr := findNestedManifest(root)
	if scanErr != nil {
		return Config{}, &UnsupportedError{Input: "nested manifest scan failed: " + scanErr.Error()}
	}
	if nested != "" {
		return Config{}, &UnsupportedError{Input: nested}
	}
	if !HasRootMarker(root) {
		return Config{}, &UnsupportedError{Input: "flat pytest layout without a root test manifest"}
	}
	return Defaults(root, DetectPytestCommand(root)), nil
}

func HasRootMarker(root string) bool {
	for _, name := range rootMarkers {
		if pathExists(filepath.Join(root, name)) {
			return true
		}
	}
	for _, name := range []string{"tests", "test"} {
		if info, err := os.Stat(filepath.Join(root, name)); err == nil && info.IsDir() {
			return true
		}
	}
	return false
}

func DetectPytestCommand(root string) []string {
	for _, rel := range []string{".venv/Scripts/pytest.exe", ".venv/bin/pytest"} {
		candidate := filepath.Join(root, filepath.FromSlash(rel))
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
			return []string{filepath.ToSlash(candidate), "-q"}
		}
	}
	return []string{"pytest", "-q"}
}

func pathExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func findNestedManifest(root string) (string, error) {
	var found string
	dirs := 0
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == root {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if entry.IsDir() {
			dirs++
			if dirs > 2048 {
				return fmt.Errorf("subproject discovery exceeded 2048 directories")
			}
			name := entry.Name()
			if skippedDirs[name] || strings.HasPrefix(name, ".") || entry.Type()&os.ModeSymlink != 0 {
				return filepath.SkipDir
			}
			if strings.Count(rel, "/") >= 6 {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.Contains(rel, "/") {
			return nil
		}
		for _, manifest := range nestedManifests {
			if entry.Name() == manifest {
				if found == "" || rel < found {
					found = rel
				}
				break
			}
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return found, nil
}
