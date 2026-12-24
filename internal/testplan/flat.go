package testplan

import (
	"os"
	"sort"
	"strings"
)

const (
	flatDefaultReason = "no root test manifest or supported flat pytest suite."
	flatMaxEntries    = 256
)

var flatLocalNames = map[string]struct{}{
	".git":          {},
	".venv":         {},
	".pytest_cache": {},
	"__pycache__":   {},
	".dfs":          {},
	".pi":           {},
	".codex":        {},
	".claude":       {},
}

var flatMetadataNames = map[string]struct{}{
	".dfs.toml":      {},
	".gitignore":     {},
	".gitattributes": {},
	".editorconfig":  {},
	"license":        {},
	"copying":        {},
}

// FlatEntry is the old flat-pytest admission result: deterministic reason and next step.
type FlatEntry struct {
	Found            bool
	Reason           string
	SuggestDiscovery bool
}

func (e FlatEntry) NextAction() string {
	if e.Found {
		return "run `dfs-cli run` to verify the whole pytest suite."
	}
	if e.SuggestDiscovery {
		return "use --discover if this repo has nested test projects, or set [tests].command in .dfs.toml for the intended suite(s)."
	}
	return "set [tests].command in .dfs.toml for the intended suite(s)."
}

// FlatPytestEntry checks whether root is a flat pytest repository with no ignored or unknown scope.
func FlatPytestEntry(root, pytestAddOpts string, scopeMatches func(sortedFiles []string) bool) FlatEntry {
	entries, err := os.ReadDir(root)
	if err != nil {
		return FlatEntry{Reason: "could not inspect the flat pytest suite."}
	}
	files := make([]string, 0)
	for index, entry := range entries {
		if index+1 > flatMaxEntries {
			return FlatEntry{Reason: "root test entry inspection exceeded its limit."}
		}
		name := entry.Name()
		lower := strings.ToLower(name)
		if _, skip := flatLocalNames[lower]; skip {
			continue
		}
		if entry.IsDir() {
			return FlatEntry{
				Reason:           "non-flat repository without a root test manifest.",
				SuggestDiscovery: true,
			}
		}
		if !entry.Type().IsRegular() {
			return FlatEntry{Reason: "root contains a link or special entry; test scope is unknown."}
		}
		if strings.HasSuffix(lower, ".py") {
			files = append(files, name)
			continue
		}
		if _, metadata := flatMetadataNames[lower]; metadata {
			continue
		}
		if strings.HasSuffix(lower, ".md") || strings.HasSuffix(lower, ".rst") {
			continue
		}
		return FlatEntry{Reason: "unrecognized root files; test scope is unknown."}
	}
	hasTest := false
	for _, name := range files {
		if strings.HasPrefix(name, "test_") || strings.HasSuffix(name, "_test.py") {
			hasTest = true
			break
		}
	}
	if !hasTest {
		return FlatEntry{Reason: flatDefaultReason}
	}
	if strings.TrimSpace(pytestAddOpts) != "" {
		return FlatEntry{Reason: "PYTEST_ADDOPTS can narrow the default pytest suite."}
	}
	sorted := append([]string(nil), files...)
	sort.Strings(sorted)
	if scopeMatches == nil || !scopeMatches(sorted) {
		return FlatEntry{Reason: "ignored Python files or unknown Git scope prevent flat pytest inference."}
	}
	return FlatEntry{Found: true}
}

// FlatPytestCommand pins pytest to the root directory without caches or external config narrowing.
func FlatPytestCommand(command []string) []string {
	result := append([]string(nil), command...)
	return append(
		result,
		"-o", "addopts=",
		"-o", "testpaths=",
		"-o", "norecursedirs=*",
		"--confcutdir=.",
		"-p", "no:cacheprovider",
	)
}
