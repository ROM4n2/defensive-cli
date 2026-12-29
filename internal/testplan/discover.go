package testplan

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const (
	discoverMaxDepth = 6
	discoverMaxDirs  = 2048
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

type DiscoveryCandidate struct {
	Path   string
	Engine string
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
					Path:   relPath,
					Engine: engine,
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
