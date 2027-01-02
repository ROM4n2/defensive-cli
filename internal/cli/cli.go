// Package cli owns entrypoint parsing, command routing, exit-code mapping and the
// Claude/Pi Stop-hook response. It does not execute gate rules itself.
package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/ROM4n2/defensive-cli/v5/internal/output"
	"github.com/ROM4n2/defensive-cli/v5/internal/run"
)

var version = "5.7.0"

type usageError struct {
	message string
}

func (e *usageError) Error() string {
	return e.message
}

// Main parses argv, routes one command and returns binary 0/1 exit codes.
func Main(args []string, stdout, stderr io.Writer) int {
	explicitCwd := ""
	index := 0
	for index < len(args) {
		current := args[index]
		switch {
		case current == "-C":
			if index+1 >= len(args) {
				return usage(stderr, "argument -C: expected one argument")
			}
			explicitCwd = args[index+1]
			index += 2
		case strings.HasPrefix(current, "-C") && len(current) > 2:
			explicitCwd = current[2:]
			index++
		default:
			goto parsedGlobal
		}
	}
parsedGlobal:
	if index >= len(args) {
		return usage(stderr, "the following arguments are required: command")
	}
	command := args[index]
	rest := args[index+1:]
	switch command {
	case "-h", "--help":
		printHelp(stdout)
		return 0
	case "--version", "version":
		if len(rest) > 0 {
			return usage(stderr, "unrecognized arguments: "+rest[0])
		}
		fmt.Fprintf(stdout, "dfs-cli %s\n", version)
		return 0
	case "inspect":
		return inspectCommand(explicitCwd, rest, stdout, stderr)
	case "run":
		return runCommand(explicitCwd, rest, stdout, stderr)
	case "check":
		return checkCommand(explicitCwd, rest, stdout, stderr)
	case "handoff":
		return handoffCommand(explicitCwd, rest, stdout, stderr)
	case "receipt":
		return receiptCommand(explicitCwd, rest, stdout, stderr)
	case "install":
		return installCommand(explicitCwd, rest, stdout, stderr)
	default:
		return usage(stderr, fmt.Sprintf(
			"argument command: invalid choice: %s (choose from 'run', 'check', 'handoff', 'receipt', 'install', 'inspect')",
			quote(command),
		))
	}
}

func usage(stderr io.Writer, message string) int {
	output.Block(
		stderr,
		"bad usage: "+message,
		"run `dfs-cli --help`; commands are run / check / handoff / receipt / install / inspect.",
	)
	return 1
}

func quote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "\\'") + "'"
}

func splitFlagValue(arg, flag string, args []string, index *int) (string, bool) {
	if strings.HasPrefix(arg, flag+"=") {
		return strings.TrimPrefix(arg, flag+"="), true
	}
	if *index+1 >= len(args) {
		return "", false
	}
	*index++
	return args[*index], true
}

func runCommand(explicitCwd string, args []string, stdout, stderr io.Writer) int {
	parsed, code := parseRunArgs(args, stderr)
	if parsed.help {
		printRunHelp(stdout)
		return 0
	}
	if code != 0 {
		return code
	}
	target := parsed.target
	acceptance := parsed.acceptance
	discover := parsed.discover
	fresh := parsed.fresh
	if discover {
		result := run.Discover(run.Options{ExplicitCwd: explicitCwd})
		if result.ExitCode != 0 {
			output.Block(stderr, result.Reason, result.Action)
			return 1
		}
		for _, line := range result.Lines {
			fmt.Fprintln(stdout, line)
		}
		return 0
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	heartbeats := output.HeartbeatReporter{Interactive: output.IsTerminalWriter(stderr)}
	result := run.Run(run.Options{
		Context: ctx, ExplicitCwd: explicitCwd, Target: target, Filter: parsed.filter, Acceptance: acceptance,
		Fresh: fresh, Version: version, OnProgress: func(event run.ProgressEvent) {
			emitRunProgress(stderr, &heartbeats, event)
		},
	})
	if result.Tail != "" {
		if result.Kind == run.KindBlocked {
			output.FailureTail(stdout, result.Tail)
			if result.LogSpill != nil {
				output.RunLogNotice(stdout, result.LogSpill.Path, result.LogSpill.Truncated, result.LogSpill.Redacted, result.LogSpill.WriteError)
			}
		} else {
			output.Tail(stdout, result.Tail)
		}
	}
	if result.Notice != "" {
		prefix := "scoped fallback to full suite: "
		if result.ImpactFallback {
			prefix = "impact fallback to full suite: "
		}
		output.NoteLine(stdout, prefix+result.Notice)
	}
	if result.DiagNote != "" {
		output.NoteLine(stdout, result.DiagNote)
	}
	if len(result.SkippedModules) > 0 {
		summaries := make([]string, len(result.SkippedModules))
		for i, mod := range result.SkippedModules {
			summaries[i] = mod.Path + " (" + mod.Reason + ")"
		}
		output.SkippedModulesNote(stdout, summaries)
	}
	switch result.Kind {
	case run.KindVerified:
		ran, reused := 0, 0
		if result.ImpactSummary != nil {
			ran = result.ImpactSummary.Ran
			reused = result.ImpactSummary.Reused
		}
		output.VerifiedWithSkipped(stdout, result.Scope, result.TreeHash, result.Runner, result.Source, result.BaselineTree, ran, reused, len(result.SkippedModules))
	case run.KindVerifiedRepository:
		output.VerifiedRepository(stdout, result.Scope, result.TreeHash)
	case run.KindTargeted:
		output.TargetedWithProof(stdout, result.Scope, result.TreeHash, result.ProofSaved)
	case run.KindReused:
		ran, reused := 0, 0
		if result.ImpactSummary != nil {
			ran = result.ImpactSummary.Ran
			reused = result.ImpactSummary.Reused
		}
		output.ReusedWithSkipped(stdout, result.Scope, result.TreeHash, result.Runner, result.Source, result.BaselineTree, ran, reused, len(result.SkippedModules))
	case run.KindBlocked:
		output.Block(stderr, result.Reason, appendVersionHint(result.Action, result.ConfigUnknownKey))
	}
	if result.Recovery != nil {
		output.ResumeRecovery(stderr, output.ResumeNotice{
			Executed: result.Recovery.Executed, Total: result.Recovery.Total,
			Saved: result.Recovery.Saved, Recheck: result.Recovery.Recheck,
			SavedKnown: result.Recovery.SavedKnown,
			SaveError:  result.Recovery.SaveError, CleanupError: result.Recovery.CleanupError,
			LoadError: result.Recovery.LoadError,
		})
	}
	return result.ExitCode
}
