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

	"github.com/ROM4n2/defensive-cli/go/internal/check"
	"github.com/ROM4n2/defensive-cli/go/internal/config"
	"github.com/ROM4n2/defensive-cli/go/internal/output"
	"github.com/ROM4n2/defensive-cli/go/internal/run"
)

const version = "5.0.0-dev"

type usageError struct {
	message string
}

func (e *usageError) Error() string {
	return e.message
}

type hookRetry struct {
	Decision string `json:"decision"`
	Reason   string `json:"reason"`
}

type hookStop struct {
	Continue      bool   `json:"continue"`
	StopReason    string `json:"stopReason"`
	SystemMessage string `json:"systemMessage"`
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
	case "--version":
		fmt.Fprintf(stdout, "dfs-cli %s\n", version)
		return 0
	case "run":
		return runCommand(explicitCwd, rest, stdout, stderr)
	case "check":
		return checkCommand(explicitCwd, rest, stdout, stderr)
	case "handoff", "install":
		return unsupported(stderr, command)
	default:
		return usage(stderr, fmt.Sprintf(
			"argument command: invalid choice: %s (choose from 'run', 'check', 'handoff', 'install')",
			quote(command),
		))
	}
}

func usage(stderr io.Writer, message string) int {
	output.Block(
		stderr,
		"bad usage: "+message,
		"run `dfs-cli --help`; commands are run / check / handoff / install.",
	)
	return 1
}

func unsupported(stderr io.Writer, subject string) int {
	output.Block(stderr, config.UnsupportedCommand(subject), config.CoverageGapAction)
	return 1
}

func quote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "\\'") + "'"
}

func printHelp(w io.Writer) {
	fmt.Fprintln(w, "usage: dfs-cli [-C DIR] <run|check|handoff|install> ...")
	fmt.Fprintln(w, "  run [TARGET] [--acceptance|--discover|--fresh]  run tests and issue a tree-hash receipt")
	fmt.Fprintln(w, "  check --mode stop [--claude-hook|--require-acceptance]  progressive gate (Stop)")
}

func runCommand(explicitCwd string, args []string, stdout, stderr io.Writer) int {
	var target *string
	positional := []string{}
	acceptance := false
	discover := false
	fresh := false
	for _, arg := range args {
		switch arg {
		case "--acceptance":
			acceptance = true
			continue
		case "--discover":
			discover = true
			continue
		case "--fresh":
			fresh = true
			continue
		case "-h", "--help":
			printHelp(stdout)
			return 0
		}
		if strings.HasPrefix(arg, "-") {
			return usage(stderr, "unrecognized arguments: "+arg)
		}
		positional = append(positional, arg)
	}
	if len(positional) > 1 {
		return usage(stderr, "unrecognized arguments: "+strings.Join(positional[1:], " "))
	}
	if len(positional) == 1 && positional[0] != "" {
		value := positional[0]
		target = &value
	}
	if fresh && (target != nil || acceptance || discover) {
		return usage(stderr, "--fresh requires a bare run without target, --acceptance or --discover")
	}
	if discover {
		if target != nil || acceptance {
			return usage(stderr, "--discover cannot be combined with a target or --acceptance")
		}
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
	result := run.Run(run.Options{
		Context: ctx, ExplicitCwd: explicitCwd, Target: target, Acceptance: acceptance,
		Fresh: fresh, OnProgress: func(event run.ProgressEvent) {
			switch event.Kind {
			case run.ProgressResumeSkipped:
				output.ProgressResumeSkipped(stderr, event.Completed, event.Total, event.ShardIDs)
			case run.ProgressShardPassed:
				output.ProgressShardPassed(stderr, event.ShardID, event.Completed, event.Total)
			case run.ProgressShardsCompleted:
				output.ProgressShardsCompleted(stderr, event.Completed, event.Total, event.ShardIDs)
			case run.ProgressShardsPending:
				output.ProgressShardsPending(stderr, event.ShardIDs)
			case run.ProgressHeartbeat:
				output.ProgressHeartbeat(stderr, event.Argv, event.Elapsed, event.Idle, event.LastOutput, event.HasOutput)
			}
		},
	})
	if result.Tail != "" {
		output.Tail(stdout, result.Tail)
	}
	switch result.Kind {
	case run.KindVerified:
		output.Verified(stdout, result.Scope, result.TreeHash)
	case run.KindVerifiedRepository:
		output.VerifiedRepository(stdout, result.Scope, result.TreeHash)
	case run.KindTargeted:
		output.Targeted(stdout, result.Scope, result.TreeHash)
	case run.KindReused:
		output.Reused(stdout, result.Scope, result.TreeHash)
	case run.KindBlocked:
		output.Block(stderr, result.Reason, result.Action)
	}
	return result.ExitCode
}

func checkCommand(explicitCwd string, args []string, stdout, stderr io.Writer) int {
	mode := "stop"
	hook := false
	requireAcceptance := false
	unsupportedSubject := ""
	for index := 0; index < len(args); index++ {
		arg := args[index]
		switch {
		case arg == "-h" || arg == "--help":
			printHelp(stdout)
			return 0
		case arg == "--claude-hook":
			hook = true
		case arg == "--require-acceptance":
			requireAcceptance = true
		case arg == "--mode":
			if index+1 >= len(args) {
				return usage(stderr, "argument --mode: expected one argument")
			}
			index++
			mode = args[index]
		case strings.HasPrefix(arg, "--mode="):
			mode = strings.TrimPrefix(arg, "--mode=")
		case arg == "--only" || arg == "--structure-base" || arg == "--budget-s" || arg == "--range":
			subject := "check " + arg
			if index+1 < len(args) {
				subject += " " + args[index+1]
				index++
			}
			if unsupportedSubject == "" {
				unsupportedSubject = subject
			}
		case arg == "--emit-baseline" || arg == "--ratchet-guard":
			if unsupportedSubject == "" {
				unsupportedSubject = "check " + arg
			}
		default:
			return usage(stderr, "unrecognized arguments: "+arg)
		}
	}
	if requireAcceptance {
		if mode != "stop" || hook || unsupportedSubject != "" {
			return usage(stderr, "--require-acceptance is a standalone local receipt check")
		}
		result := check.RequireAcceptance(check.Options{ExplicitCwd: explicitCwd})
		if result.ExitCode == 0 {
			fmt.Fprintln(stdout, result.Pass)
			return 0
		}
		output.Block(stderr, result.Reason, result.Action)
		return 1
	}
	if hook && (mode != "stop" || unsupportedSubject != "") {
		return usage(stderr, "--claude-hook is only for the Stop hook")
	}
	if unsupportedSubject != "" {
		return unsupported(stderr, unsupportedSubject)
	}
	switch mode {
	case "stop":
	case "pre-commit", "ci", "pre-push":
		return unsupported(stderr, "check --mode "+mode)
	default:
		return usage(stderr, fmt.Sprintf(
			"argument --mode: invalid choice: %s (choose from 'stop', 'pre-commit', 'ci', 'pre-push')",
			quote(mode),
		))
	}

	result := check.Stop(check.Options{ExplicitCwd: explicitCwd, ClaudeHook: hook})
	if hook {
		if result.Allowed {
			return 0
		}
		message := fmt.Sprintf("[BLOCK] %s\n[NEXT] %s", result.Reason, result.Action)
		if result.Retry {
			_ = output.JSONLine(stdout, hookRetry{Decision: "block", Reason: message})
		} else {
			_ = output.JSONLine(stdout, hookStop{
				Continue: false, StopReason: message, SystemMessage: message,
			})
		}
		return 0
	}
	if !result.Allowed {
		output.Block(stderr, result.Reason, result.Action)
		return 1
	}
	return 0
}
