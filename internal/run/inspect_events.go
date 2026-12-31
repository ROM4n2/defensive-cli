package run

import (
	"fmt"

	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
)

// InspectEvents displays up to the latest CLIEventsMaxEntries redacted local
// CLI friction events from <git-dir>/dfs-cli-events.jsonl without loading or
// requiring .dfs.toml. It is strictly read-only and never mutates the worktree,
// index, or state files.
func InspectEvents(options Options) InspectResult {
	result := InspectResult{
		Action: "events are local redacted telemetry under <git-dir>/dfs-cli-events.jsonl (omitted from receipt --markdown).",
	}
	gitDir, errRes, ok := resolveReadOnlyGitDir(options.ExplicitCwd, "--events")
	if !ok {
		return errRes
	}
	events := storage.LoadCLIEvents(storage.CLIEventsPath(gitDir))
	if len(events) == 0 {
		result.Lines = []string{"CLI events: none recorded (read-only)."}
		return result
	}
	result.Lines = append(result.Lines, fmt.Sprintf("CLI events (last %d/%d, redacted, read-only):", len(events), storage.CLIEventsMaxEntries))
	for _, ev := range events {
		header := ev.Kind
		if ev.Severity != "" {
			header = "[" + ev.Severity + "] " + header
		}
		if ev.Command != "" {
			header += " (" + ev.Command
			if ev.Version != "" {
				header += " " + ev.Version
			}
			header += ")"
		}
		if ev.Timestamp != "" {
			header = "[" + ev.Timestamp + "] " + header
		}
		if ev.Detail != "" {
			result.Lines = append(result.Lines, "  - "+header+": "+ev.Detail)
		} else {
			result.Lines = append(result.Lines, "  - "+header)
		}
	}
	return result
}
