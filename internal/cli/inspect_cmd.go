package cli

import (
	"fmt"
	"io"

	"github.com/ROM4n2/defensive-cli/internal/output"
	"github.com/ROM4n2/defensive-cli/internal/run"
)

func inspectCommand(explicitCwd string, args []string, stdout, stderr io.Writer) int {
	toml := false
	impact := false
	events := false
	for _, arg := range args {
		switch arg {
		case "-h", "--help":
			fmt.Fprintln(stdout, "usage: dfs-cli [-C DIR] inspect [--toml|--impact|--events]")
			fmt.Fprintln(stdout, "  inspect repository test runners; optionally print a reviewable full-command TOML proposal")
			fmt.Fprintln(stdout, "  --impact  offline Go import graph candidates; full verification remains required")
			fmt.Fprintln(stdout, "  --events  read-only local CLI friction events (does not require .dfs.toml to parse)")
			return 0
		case "--events":
			if events || toml || impact {
				return usage(stderr, "--events cannot be combined or repeated")
			}
			events = true
		case "--impact":
			if impact || toml || events {
				return usage(stderr, "--impact cannot be combined or repeated")
			}
			impact = true
		case "--toml":
			if toml || impact || events {
				return usage(stderr, "duplicate --toml")
			}
			toml = true
		default:
			return usage(stderr, "unrecognized arguments: "+arg)
		}
	}
	var result run.InspectResult
	switch {
	case events:
		result = run.InspectEvents(run.Options{ExplicitCwd: explicitCwd})
	case impact:
		result = run.InspectImpact(run.Options{ExplicitCwd: explicitCwd})
	default:
		result = run.Inspect(run.Options{ExplicitCwd: explicitCwd})
	}
	if result.ExitCode != 0 || (toml && result.TOML == "") {
		output.Block(stderr, result.Reason, result.Action)
		return 1
	}
	if toml {
		if _, err := io.WriteString(stdout, result.TOML); err != nil {
			output.Block(stderr, "inspect could not write TOML proposal", "retry with a writable output stream.")
			return 1
		}
		return 0
	}
	for _, line := range result.Lines {
		fmt.Fprintln(stdout, line)
	}
	fmt.Fprintln(stdout, "[NEXT] "+result.Action)
	return 0
}
