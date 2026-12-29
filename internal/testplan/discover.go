package testplan

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const (
	discoverMaxDepth          = 6
	discoverMaxDirs           = 2048
	runtimeNodeManifestLimit  = 256 * 1024
	runtimeNodeScanMaxDepth   = 6
	runtimeNodeScanMaxDirs    = 512
	runtimeNodeScanMaxEntries = 4096
)

var discoverIgnoredParts = map[string]struct{}{
	"node_modules": {},
	"vendor":       {},
	"venv":         {},
	"env":          {},
	"__pycache__":  {},
	"dist":         {},
	"build":        {},
	"testdata":     {},
	"fixtures":     {},
	"__fixtures__": {},
	"tests":        {},
	"test":         {},
}

var discoverManifestEngines = map[string]string{
	"go.mod":              "go",
	"package.json":        "node",
	"pyproject.toml":      "python",
	"setup.py":            "python",
	"setup.cfg":           "python",
	"pytest.ini":          "python",
	"tox.ini":             "python",
	"Cargo.toml":          "rust",
	"build.gradle":        "gradle",
	"build.gradle.kts":    "gradle",
	"settings.gradle":     "gradle",
	"settings.gradle.kts": "gradle",
	"pom.xml":             "maven",
}

func discoverManifestEngine(name string) (string, bool) {
	if engine, ok := discoverManifestEngines[name]; ok {
		return engine, true
	}
	lower := strings.ToLower(name)
	if strings.HasSuffix(lower, ".sln") || strings.HasSuffix(lower, ".csproj") {
		return "dotnet", true
	}
	return "", false
}

var knownNodeTestDeps = map[string]struct{}{
	"jest":             {},
	"vitest":           {},
	"mocha":            {},
	"ava":              {},
	"tap":              {},
	"jasmine":          {},
	"karma":            {},
	"playwright":       {},
	"@playwright/test": {},
	"cypress":          {},
	"uvu":              {},
	"ts-jest":          {},
	"@vitest/ui":       {},
	"@jest/globals":    {},
	"bun-types":        {},
}

var runtimeNodeIgnoredDirs = map[string]struct{}{
	"node_modules": {},
	"dist":         {},
	"build":        {},
	"vendor":       {},
	".git":         {},
}

var runtimeNodeTestExts = map[string]struct{}{
	".js":  {},
	".jsx": {},
	".ts":  {},
	".tsx": {},
	".mjs": {},
	".cjs": {},
	".mts": {},
	".cts": {},
}

func isNodeTestFileName(name string) bool {
	lower := strings.ToLower(name)
	if strings.HasPrefix(lower, "jest.config.") || strings.HasPrefix(lower, "vitest.config.") {
		return true
	}
	ext := filepath.Ext(lower)
	if _, ok := runtimeNodeTestExts[ext]; !ok {
		return false
	}
	base := strings.TrimSuffix(lower, ext)
	return strings.HasSuffix(base, ".test") || strings.HasSuffix(base, ".spec")
}

// isRuntimeOnlyNodeSubproject reports whether dir contains a bounded, valid
// package.json with no test/pretest/posttest scripts, no workspace config, no
// known JS/TS test runner dependencies, and no test files in a bounded walk.
// Any error, symlink, malformed manifest, or scan-limit hit fails closed (false).
func isRuntimeOnlyNodeSubproject(dir string) bool {
	manifestPath := filepath.Join(dir, "package.json")
	info, err := os.Lstat(manifestPath)
	if err != nil || !info.Mode().IsRegular() || info.Size() > runtimeNodeManifestLimit {
		return false
	}
	f, err := os.Open(manifestPath)
	if err != nil {
		return false
	}
	defer f.Close()
	body, err := io.ReadAll(io.LimitReader(f, runtimeNodeManifestLimit+1))
	if err != nil || len(body) > runtimeNodeManifestLimit {
		return false
	}
	var pkg struct {
		Scripts         map[string]string `json:"scripts"`
		Dependencies    map[string]string `json:"dependencies"`
		DevDependencies map[string]string `json:"devDependencies"`
		Workspaces      json.RawMessage   `json:"workspaces"`
	}
	if json.Unmarshal(body, &pkg) != nil {
		return false
	}
	ws := strings.TrimSpace(string(pkg.Workspaces))
	if ws != "" && ws != "null" {
		return false
	}
	if _, err := os.Lstat(filepath.Join(dir, "pnpm-workspace.yaml")); err == nil {
		return false
	}
	for _, key := range []string{"test", "pretest", "posttest"} {
		if strings.TrimSpace(pkg.Scripts[key]) != "" {
			return false
		}
	}
	for dep := range pkg.Dependencies {
		if _, isTest := knownNodeTestDeps[strings.ToLower(strings.TrimSpace(dep))]; isTest {
			return false
		}
	}
	for dep := range pkg.DevDependencies {
		if _, isTest := knownNodeTestDeps[strings.ToLower(strings.TrimSpace(dep))]; isTest {
			return false
		}
	}
	dirsVisited := 0
	entriesVisited := 0
	var walk func(current string, depth int) bool
	walk = func(current string, depth int) bool {
		dirsVisited++
		if dirsVisited > runtimeNodeScanMaxDirs {
			return false
		}
		entries, err := os.ReadDir(current)
		if err != nil {
			return false
		}
		if len(entries)+entriesVisited > runtimeNodeScanMaxEntries {
			return false
		}
		entriesVisited += len(entries)
		var children []string
		for _, entry := range entries {
			name := entry.Name()
			if entry.Type()&os.ModeSymlink != 0 {
				continue
			}
			if entry.IsDir() {
				lower := strings.ToLower(name)
				if lower == "__tests__" {
					return false
				}
				if _, ignored := runtimeNodeIgnoredDirs[lower]; ignored {
					continue
				}
				children = append(children, name)
				continue
			}
			if entry.Type().IsRegular() && isNodeTestFileName(name) {
				return false
			}
		}
		if depth >= runtimeNodeScanMaxDepth && len(children) > 0 {
			return false
		}
		for _, name := range children {
			if !walk(filepath.Join(current, name), depth+1) {
				return false
			}
		}
		return true
	}
	return walk(dir, 0)
}

type DiscoveryCandidate struct {
	Path        string
	Engine      string
	RuntimeOnly bool
}

// Discover lists eligible nested test manifests without executing anything.
func Discover(root string) ([]DiscoveryCandidate, error) {
	rootResolved := resolve(root)
	visited := 0
	candidates := make([]DiscoveryCandidate, 0)
	var walk func(current string, depth int) error
	walk = func(current string, depth int) error {
		visited++
		if visited > discoverMaxDirs {
			return fmt.Errorf("subproject discovery exceeded %d directories.", discoverMaxDirs)
		}
		entries, err := os.ReadDir(current)
		if err != nil {
			return fmt.Errorf("cannot inspect subprojects: %v.", err)
		}
		children := make([]string, 0)
		files := make(map[string]bool)
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() {
				if entry.Type()&os.ModeSymlink != 0 {
					continue
				}
				if eligibleDiscoveryPart(name) {
					children = append(children, name)
				}
				continue
			}
			if entry.Type().IsRegular() {
				files[name] = true
			}
		}
		sort.Strings(children)
		if depth >= discoverMaxDepth && len(children) > 0 {
			return fmt.Errorf("subproject discovery exceeded depth %d.", discoverMaxDepth)
		}
		if current != rootResolved {
			relPath := relPosix(rootResolved, current)
			seenEngines := make(map[string]bool)
			for name := range files {
				engine, ok := discoverManifestEngine(name)
				if !ok || seenEngines[engine] {
					continue
				}
				info, statErr := os.Lstat(filepath.Join(current, name))
				if statErr != nil || !info.Mode().IsRegular() {
					continue
				}
				seenEngines[engine] = true
				candidates = append(candidates, DiscoveryCandidate{
					Path:        relPath,
					Engine:      engine,
					RuntimeOnly: engine == "node" && isRuntimeOnlyNodeSubproject(current),
				})
			}
		}
		for _, name := range children {
			if err := walk(filepath.Join(current, name), depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(rootResolved, 0); err != nil {
		return nil, err
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].Path != candidates[j].Path {
			return candidates[i].Path < candidates[j].Path
		}
		return candidates[i].Engine < candidates[j].Engine
	})
	return candidates, nil
}

func eligibleDiscoveryPart(name string) bool {
	if name == "" || strings.HasPrefix(name, ".") {
		return false
	}
	_, ignored := discoverIgnoredParts[strings.ToLower(name)]
	return !ignored
}
