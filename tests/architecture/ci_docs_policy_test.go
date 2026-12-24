package architecture

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestCIDocsOnlyPathsAreConservativeSubset(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(moduleRoot(t), ".github", "ci", "docs-only-paths.txt"))
	if err != nil {
		t.Fatal(err)
	}
	paths := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	input := selfScopeInput(t)
	seen := map[string]bool{}
	for _, path := range paths {
		if path != "README.md" && path != "README.en.md" {
			t.Fatalf("CI must not skip platform checks for policy or unknown path %q", path)
		}
		if seen[path] || !slices.Contains(input.NoTestPaths, path) {
			t.Fatalf("CI prose path %q must be a unique path in local no-test scopes", path)
		}
		seen[path] = true
	}
	if len(seen) != 2 {
		t.Fatalf("expected the two reviewed README paths, got %v", paths)
	}
}
