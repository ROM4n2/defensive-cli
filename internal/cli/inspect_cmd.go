package cli

import (
	"fmt"
	"io"

	"github.com/ROM4n2/defensive-cli/v5/internal/output"
	"github.com/ROM4n2/defensive-cli/v5/internal/run"
)

func inspectCommand(explicitCwd string, args []string, stdout, stderr io.Writer) int {
	toml := false
	schema := false
	impact := false
	events := false
	stats := false
	jsonOutput := false
	for _, arg := range args {
		switch arg {
		case "-h", "--help":
			fmt.Fprintln(stdout, "usage: dfs-cli [-C DIR] inspect [--toml|--schema|--impact|--events|--stats] [--json]")
			fmt.Fprintln(stdout, "  --toml    propose repo .dfs.toml (or commented template if declined)")
			fmt.Fprintln(stdout, "  --schema  print full commented .dfs.toml schema reference (works anywhere)")
			fmt.Fprintln(stdout, "  --impact  offline Go impact plan (single/multi-module; advisory only)")
			fmt.Fprintln(stdout, "  --events  read-only local CLI friction events (works if .dfs.toml fails)")
			fmt.Fprintln(stdout, "  --stats   read-only bounded run observability stats (not acceptance evidence)")
			fmt.Fprintln(stdout, "  --json    machine-readable JSON output (valid with --impact, --stats, or --events)")
			return 0
		case "--json":
			if jsonOutput {
				return usage(stderr, "duplicate --json")
			}
			jsonOutput = true
		case "--schema":
			if schema || toml || impact || events || stats {
				return usage(stderr, "--schema cannot be combined or repeated")
			}
			schema = true
		case "--stats":
			if stats || events || toml || impact || schema {
				return usage(stderr, "--stats cannot be combined or repeated")
			}
			stats = true
		case "--events":
			if events || toml || impact || stats || schema {
				return usage(stderr, "--events cannot be combined or repeated")
			}
			events = true
		case "--impact":
			if impact || toml || events || stats || schema {
				return usage(stderr, "--impact cannot be combined or repeated")
			}
			impact = true
		case "--toml":
			if toml || impact || events || stats || schema {
				return usage(stderr, "duplicate --toml")
			}
			toml = true
		default:
			return usage(stderr, "unrecognized arguments: "+arg)
		}
	}
	if jsonOutput && !stats && !events && !impact {
		return usage(stderr, "--json is supported only with --impact, --stats, or --events")
	}
	var result run.InspectResult
	switch {
	case schema:
		result = run.InspectSchema()
		if _, err := io.WriteString(stdout, result.TOML); err != nil {
			output.Block(stderr, "inspect could not write schema reference", "retry with a writable output stream.")
			return 1
		}
		return 0
	case stats:
		if jsonOutput {
			result = run.InspectStatsJSON(run.Options{ExplicitCwd: explicitCwd})
		} else {
			result = run.InspectStats(run.Options{ExplicitCwd: explicitCwd})
		}
	case events:
		if jsonOutput {
			result = run.InspectEventsJSON(run.Options{ExplicitCwd: explicitCwd})
		} else {
			result = run.InspectEvents(run.Options{ExplicitCwd: explicitCwd})
		}
	case impact:
		if jsonOutput {
			result = run.InspectImpactJSON(run.Options{ExplicitCwd: explicitCwd})
		} else {
			result = run.InspectImpact(run.Options{ExplicitCwd: explicitCwd})
		}
	default:
		result = run.Inspect(run.Options{ExplicitCwd: explicitCwd})
	}
	if result.ExitCode != 0 || (toml && result.TOML == "") {
		if toml && result.Template != "" {
			_, _ = io.WriteString(stdout, result.Template)
		}
		output.Block(stderr, result.Reason, result.Action)
		return 1
	}
	if jsonOutput {
		if _, err := io.WriteString(stdout, result.JSON); err != nil {
			output.Block(stderr, "inspect could not write JSON output", "retry with a writable output stream.")
			return 1
		}
		return 0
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
