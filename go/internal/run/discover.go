package run

import (
	"os"

	"github.com/ROM4n2/defensive-cli/go/internal/config"
	"github.com/ROM4n2/defensive-cli/go/internal/git"
	"github.com/ROM4n2/defensive-cli/go/internal/testplan"
)

// DiscoverResult is the read-only --discover outcome rendered by cli.
type DiscoverResult struct {
	ExitCode int
	Lines    []string
	Reason   string
	Action   string
}

// Discover identifies flat pytest or nested test entries without executing tests or writing receipts.
func Discover(options Options) DiscoverResult {
	root := resolveRoot(options.ExplicitCwd)
	var entry *testplan.FlatEntry
	if !config.HasRootMarker(root) {
		detected := testplan.FlatPytestEntry(
			root, os.Getenv("PYTEST_ADDOPTS"),
			func(files []string) bool { return git.VisibleFiles(root, files) },
		)
		entry = &detected
	}
	if entry != nil && entry.Found {
		return DiscoverResult{
			ExitCode: 0,
			Lines: []string{
				"Root entry: flat pytest suite (no tests executed).",
				"[NEXT] " + entry.NextAction(),
			},
		}
	}
	candidates, err := testplan.Discover(root)
	if err != nil {
		return DiscoverResult{
			ExitCode: 1,
			Reason:   "discover: " + err.Error(),
			Action:   "set [tests].command in .dfs.toml for the intended suite(s).",
		}
	}
	lines := make([]string, 0, len(candidates)+3)
	if len(candidates) > 0 {
		lines = append(lines, "Nested test project candidates (no tests executed):")
		for _, candidate := range candidates {
			lines = append(lines, "  "+candidate.Path+" ("+candidate.Engine+")")
		}
	} else {
		lines = append(lines, "No eligible nested test manifests found (no tests executed).")
		if entry != nil {
			lines = append(lines, "Root entry: "+entry.Reason)
		}
	}
	lines = append(lines, "[NEXT] set [tests].command in .dfs.toml for the intended suite(s).")
	return DiscoverResult{ExitCode: 0, Lines: lines}
}
