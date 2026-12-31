package run

import (
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/ROM4n2/defensive-cli/v5/internal/config"
	"github.com/ROM4n2/defensive-cli/v5/internal/git"
	"github.com/ROM4n2/defensive-cli/v5/internal/testplan"
)

type InspectResult struct {
	Lines    []string
	TOML     string
	JSON     string
	Template string
	Reason   string
	Action   string
	ExitCode int
}

// Inspect is an explicit, static repository discovery. It never calls Run or
// starts a project test/configuration command, and never writes state.
func Inspect(options Options) InspectResult {
	result := InspectResult{Lines: []string{"Static inspection only; no tests executed or receipt written."},
		Action: "run `dfs-cli inspect --toml` for a repo template or `dfs-cli inspect --schema` for all .dfs.toml options (propose protected .dfs.toml edits for user approval)."}
	root := resolveRoot(options.ExplicitCwd)
	if root == "" || !git.IsInsideWorkTree(root) {
		result.Reason, result.ExitCode = "inspect requires a Git worktree", 1
		return result
	}
	facts, err := config.InspectRoot(root)
	if err != nil {
		result.Reason, result.ExitCode = "inspect could not open repository", 1
		return result
	}
	if facts.ExistingConfig {
		result.Lines = append(result.Lines, "Configuration: existing .dfs.toml (preserved).")
	}
	if len(facts.Projects) == 0 && !config.HasRootMarker(root) {
		entry := testplan.FlatPytestEntry(root, os.Getenv("PYTEST_ADDOPTS"),
			func(files []string) bool { return git.VisibleFiles(root, files) })
		if entry.Found {
			facts.Projects = append(facts.Projects, config.ProjectHint{
				Engine: "Python", Runner: "pytest (flat suite)", Command: []string{"pytest", "-q"},
				Capabilities: "pytest targeted runs; optional pytest-testmon/xdist"})
		}
	}
	for _, hint := range facts.Projects {
		result.Lines = append(result.Lines, fmt.Sprintf("Root: %s / %s", hint.Engine, hint.Runner))
		if hint.Capabilities != "" {
			result.Lines = append(result.Lines, "  Reusable: "+hint.Capabilities+" (not probed).")
		}
		if hint.Note != "" {
			result.Lines = append(result.Lines, "  Manual review: "+hint.Note+".")
		}
		if len(hint.Command) != 0 {
			tool := "not found on PATH"
			if _, err := exec.LookPath(hint.Command[0]); err == nil {
				tool = "found on PATH (not executed)"
			}
			if hint.Engine == "Python" {
				if config.HasLocalPytestCandidate(root) {
					tool += "; local venv candidate exists, activate before use"
				}
			}
			result.Lines = append(result.Lines, "  Tool: "+hint.Command[0]+" ("+tool+").")
		}
	}
	nested, err := testplan.Discover(root)
	hasBlockingNested := false
	if err != nil {
		result.Reason = "nested project discovery incomplete"
	} else {
		seen := map[string]bool{}
		for _, candidate := range nested {
			if !candidate.RuntimeOnly {
				hasBlockingNested = true
			}
			key := fmt.Sprintf("%q (%s)", candidate.Path, candidate.Engine)
			if candidate.RuntimeOnly {
				key = fmt.Sprintf("%q (%s, runtime-only)", candidate.Path, candidate.Engine)
			}
			if !seen[key] {
				seen[key] = true
				if len(seen) <= 32 {
					result.Lines = append(result.Lines, "Nested candidate: "+key)
				}
			}
		}
		if len(seen) > 32 {
			result.Lines = append(result.Lines, fmt.Sprintf("... %d additional nested candidates", len(seen)-32))
		}
		if hasBlockingNested {
			result.Reason = "nested projects require a reviewed whole-repository command"
		}
	}
	const existingConfigAdvisoryHeader = "# Advisory proposal only: existing .dfs.toml was preserved and not modified.\n# Diff it against your .dfs.toml and merge reviewed keys manually.\n# See `dfs-cli inspect --schema` for all supported options.\n"
	switch {
	case result.Reason != "":
	case len(facts.Projects) != 1:
		result.Reason = "no unique root runner; mixed or unknown project"
	case facts.Projects[0].Engine == "Python" && strings.TrimSpace(os.Getenv("PYTEST_ADDOPTS")) != "":
		result.Reason = "PYTEST_ADDOPTS can alter the full test entry; review manually"
	case len(facts.Projects[0].Command) == 0:
		result.Reason = "root test command could not be safely inferred"
	default:
		command := facts.Projects[0].Command
		// A flat pytest proposal must preserve the old flat-suite restrictions.
		if facts.Projects[0].Runner == "pytest (flat suite)" {
			command = testplan.FlatPytestCommand(command)
		}
		value, err := config.TestCommandTOML(command)
		if err != nil {
			result.Reason = "could not render a TOML proposal"
		} else {
			if facts.ExistingConfig {
				value = existingConfigAdvisoryHeader + value
				result.Action = "existing .dfs.toml is preserved; diff `dfs-cli inspect --toml` against it and merge reviewed keys manually (`dfs-cli inspect --schema` lists all options)."
			} else {
				result.Action = "use `dfs-cli inspect --toml`, review the proposal, then create .dfs.toml and establish a full test baseline."
			}
			result.TOML = value
			result.Lines = append(result.Lines, "Suggested full entry: "+strings.Join(command, " "))
		}
	}
	if result.Reason != "" {
		if result.TOML == "" && result.ExitCode == 0 {
			tmpl := buildDeclinedTOMLTemplate(facts, nested, result.Reason)
			if facts.ExistingConfig {
				tmpl = existingConfigAdvisoryHeader + tmpl
			}
			result.Template = tmpl
		}
		if facts.ExistingConfig {
			result.Action = "existing .dfs.toml is preserved; diff `dfs-cli inspect --toml` against it and merge reviewed keys manually (`dfs-cli inspect --schema` lists all options)."
		}
		result.Lines = append(result.Lines, "No proposal: "+result.Reason+".")
	}
	return result
}
