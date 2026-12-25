// Package cli owns entrypoint parsing, command routing, exit-code mapping and the
// Claude/Pi Stop-hook response. It does not execute gate rules itself.
package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"

	"github.com/ROM4n2/defensive-cli/internal/check"
	"github.com/ROM4n2/defensive-cli/internal/git"
	"github.com/ROM4n2/defensive-cli/internal/handoff"
	"github.com/ROM4n2/defensive-cli/internal/install"
	"github.com/ROM4n2/defensive-cli/internal/output"
	"github.com/ROM4n2/defensive-cli/internal/run"
)

var version = "5.1.0"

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

func printHelp(w io.Writer) {
	fmt.Fprintln(w, "usage: dfs-cli [-C DIR] <run|check|handoff|receipt|install|inspect> ...")
	fmt.Fprintln(w, "  inspect [--toml|--impact|--events]  read-only runner discovery, impact graph, or local CLI events")
	fmt.Fprintln(w, "  run [TARGET] [--acceptance|--discover|--fresh]  run tests and issue a tree-hash receipt")
	fmt.Fprintln(w, "  receipt [--format text|markdown] [--markdown]  read-only receipt summary (does not run tests or issue a receipt)")
	fmt.Fprintln(w, "  check --mode stop [--claude-hook|--pi-hook|--require-acceptance]  progressive gate (Stop)")
	fmt.Fprintln(w, "  check --mode pre-commit|ci [--only STEP] [--emit-baseline] [--ratchet-guard] [--structure-base REV]  audit gate")
	fmt.Fprintln(w, "  handoff rotate|verify [--target DIR] [--json]  session handoff rotation and verification")
	fmt.Fprintln(w, "  install [--target DIR] [--agent none|claude|pi] [--dry-run] [--print]  mount overlay pre-commit and agent Stop hook")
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
	heartbeats := output.HeartbeatReporter{Interactive: output.IsTerminalWriter(stderr)}
	result := run.Run(run.Options{
		Context: ctx, ExplicitCwd: explicitCwd, Target: target, Acceptance: acceptance,
		Fresh: fresh, Version: version, OnProgress: func(event run.ProgressEvent) {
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
				heartbeats.EmitEvent(stderr, toOutputHeartbeatEvent(event))
			}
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
	switch result.Kind {
	case run.KindVerified:
		reused := 0
		if result.ImpactSummary != nil {
			reused = result.ImpactSummary.Reused
		}
		output.VerifiedWithProvenance(stdout, result.Scope, result.TreeHash, result.Source, result.BaselineTree, reused)
	case run.KindVerifiedRepository:
		output.VerifiedRepository(stdout, result.Scope, result.TreeHash)
	case run.KindTargeted:
		output.Targeted(stdout, result.Scope, result.TreeHash)
	case run.KindReused:
		reused := 0
		if result.ImpactSummary != nil {
			reused = result.ImpactSummary.Reused
		}
		output.ReusedWithProvenance(stdout, result.Scope, result.TreeHash, result.Source, result.BaselineTree, reused)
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

type checkArgs struct {
	mode              string
	only              string
	emitBaseline      bool
	ratchetGuard      bool
	structureBase     *string
	budgetS           int
	rangeSpec         *string
	claudeHook        bool
	piHook            bool
	requireAcceptance bool
}

func parseCheckArgs(args []string, stdout, stderr io.Writer) (checkArgs, int, bool) {
	parsed := checkArgs{mode: "stop", budgetS: 180}
	for index := 0; index < len(args); index++ {
		arg := args[index]
		switch {
		case arg == "-h" || arg == "--help":
			printHelp(stdout)
			return parsed, 0, false
		case arg == "--claude-hook":
			parsed.claudeHook = true
		case arg == "--pi-hook":
			parsed.piHook = true
		case arg == "--require-acceptance":
			parsed.requireAcceptance = true
		case arg == "--emit-baseline":
			parsed.emitBaseline = true
		case arg == "--ratchet-guard":
			parsed.ratchetGuard = true
		case arg == "--mode" || strings.HasPrefix(arg, "--mode="):
			value, ok := splitFlagValue(arg, "--mode", args, &index)
			if !ok {
				return parsed, usage(stderr, "argument --mode: expected one argument"), false
			}
			parsed.mode = value
		case arg == "--only" || strings.HasPrefix(arg, "--only="):
			value, ok := splitFlagValue(arg, "--only", args, &index)
			if !ok {
				return parsed, usage(stderr, "argument --only: expected one argument"), false
			}
			parsed.only = value
		case arg == "--structure-base" || strings.HasPrefix(arg, "--structure-base="):
			value, ok := splitFlagValue(arg, "--structure-base", args, &index)
			if !ok {
				return parsed, usage(stderr, "argument --structure-base: expected one argument"), false
			}
			parsed.structureBase = &value
		case arg == "--budget-s" || strings.HasPrefix(arg, "--budget-s="):
			value, ok := splitFlagValue(arg, "--budget-s", args, &index)
			if !ok {
				return parsed, usage(stderr, "argument --budget-s: expected one argument"), false
			}
			number, convErr := strconv.Atoi(value)
			if convErr != nil {
				return parsed, usage(stderr, fmt.Sprintf("argument --budget-s: invalid int value: %s", quote(value))), false
			}
			parsed.budgetS = number
		case arg == "--range" || strings.HasPrefix(arg, "--range="):
			value, ok := splitFlagValue(arg, "--range", args, &index)
			if !ok {
				return parsed, usage(stderr, "argument --range: expected one argument"), false
			}
			parsed.rangeSpec = &value
		default:
			return parsed, usage(stderr, "unrecognized arguments: "+arg), false
		}
	}
	switch parsed.mode {
	case "stop", "pre-commit", "ci", "pre-push":
	default:
		return parsed, usage(stderr, fmt.Sprintf(
			"argument --mode: invalid choice: %s (choose from 'stop', 'pre-commit', 'ci', 'pre-push')",
			quote(parsed.mode),
		)), false
	}
	switch parsed.only {
	case "", "hygiene", "structure", "map-status", "leak":
	default:
		return parsed, usage(stderr, fmt.Sprintf(
			"argument --only: invalid choice: %s (choose from 'hygiene', 'structure', 'map-status', 'leak')",
			quote(parsed.only),
		)), false
	}
	return parsed, 0, true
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

func renderCheckEvents(stdout, stderr io.Writer, result check.Result) int {
	for _, event := range result.Events {
		switch event.Kind {
		case check.EventPass:
			output.PassLine(stdout, event.Text)
		case check.EventBlock:
			output.BlockLine(stderr, event.Text)
		case check.EventNext:
			output.NextLine(stderr, appendVersionHint(event.Text, result.ConfigUnknownKey))
		case check.EventFinding:
			output.FindingLine(stderr, event.Text)
		case check.EventDetail:
			output.Indented(stderr, event.Text)
		case check.EventFail:
			output.FailLine(stderr, event.Text)
		case check.EventSkip:
			output.SkipLine(stdout, event.Text)
		case check.EventNotice:
			output.NoticeLine(stdout, event.Text)
		case check.EventBaseline:
			output.BaselineLine(stdout, event.Text)
		case check.EventIndented:
			output.Indented(stdout, event.Text)
		case check.EventStderrLine:
			fmt.Fprintln(stderr, event.Text)
		}
	}
	return result.ExitCode
}

func checkCommand(explicitCwd string, args []string, stdout, stderr io.Writer) int {
	parsed, code, proceed := parseCheckArgs(args, stdout, stderr)
	if !proceed {
		return code
	}
	if parsed.piHook && (parsed.claudeHook || parsed.mode != "stop" || parsed.only != "" ||
		parsed.emitBaseline || parsed.ratchetGuard || parsed.requireAcceptance || parsed.structureBase != nil) {
		return usage(stderr, "--pi-hook is only for --mode stop and cannot combine with --claude-hook or audit flags")
	}
	if parsed.structureBase != nil {
		trimmed := strings.TrimSpace(*parsed.structureBase)
		if trimmed == "" || parsed.mode != "ci" || (parsed.only != "" && parsed.only != "structure") ||
			parsed.emitBaseline || parsed.requireAcceptance || parsed.claudeHook {
			return usage(stderr, "--structure-base requires --mode ci with the structure step and no --emit-baseline")
		}
	}
	if parsed.requireAcceptance {
		if parsed.mode != "stop" || parsed.only != "" || parsed.emitBaseline || parsed.ratchetGuard || parsed.claudeHook {
			return usage(stderr, "--require-acceptance is a standalone local receipt check")
		}
		result := check.RequireAcceptance(check.Options{ExplicitCwd: explicitCwd, Version: version})
		if result.ExitCode == 0 {
			fmt.Fprintln(stdout, result.Pass)
			return 0
		}
		output.Block(stderr, result.Reason, appendVersionHint(result.Action, result.ConfigUnknownKey))
		return 1
	}
	if parsed.claudeHook && (parsed.mode != "stop" || parsed.only != "" || parsed.emitBaseline || parsed.ratchetGuard) {
		return usage(stderr, "--claude-hook is only for the Stop hook")
	}
	options := check.Options{
		ExplicitCwd:   explicitCwd,
		ClaudeHook:    parsed.claudeHook,
		Mode:          parsed.mode,
		Only:          parsed.only,
		EmitBaseline:  parsed.emitBaseline,
		RatchetGuard:  parsed.ratchetGuard,
		StructureBase: parsed.structureBase,
		BudgetS:       parsed.budgetS,
		Range:         parsed.rangeSpec,
		Version:       version,
	}
	if parsed.emitBaseline && parsed.mode != "pre-push" {
		return renderCheckEvents(stdout, stderr, check.EmitBaseline(options))
	}
	switch parsed.mode {
	case "pre-commit":
		return renderCheckEvents(stdout, stderr, check.PreCommit(options))
	case "ci":
		return renderCheckEvents(stdout, stderr, check.CI(options))
	case "pre-push":
		return renderCheckEvents(stdout, stderr, check.PrePush(options))
	case "stop":
		if parsed.only != "" {
			return renderCheckEvents(stdout, stderr, check.StopOnly(options))
		}
	}
	result := check.Stop(check.Options{ExplicitCwd: explicitCwd, ClaudeHook: parsed.claudeHook, Version: version})
	if parsed.piHook {
		return renderPiHook(stdout, stderr, result)
	}
	if parsed.claudeHook {
		if result.Allowed {
			return 0
		}
		message := fmt.Sprintf("[BLOCK] %s\n[NEXT] %s", result.Reason, result.Action)
		var writeErr error
		if result.Retry {
			writeErr = output.JSONLine(stdout, hookRetry{Decision: "block", Reason: message})
		} else {
			writeErr = output.JSONLine(stdout, hookStop{
				Continue: false, StopReason: message, SystemMessage: message,
			})
		}
		if writeErr != nil {
			output.Block(stderr,
				"failed to write Stop hook JSON: "+writeErr.Error(),
				"fix the hook output stream, then re-run `dfs-cli check --mode stop` manually.",
			)
			return 1
		}
		return 0
	}
	if !result.Allowed {
		output.Block(stderr, result.Reason, appendVersionHint(result.Action, result.ConfigUnknownKey))
		return 1
	}
	return 0
}

func resolveInstallRoot(explicitCwd, target string) string {
	if target != "." {
		if target == "" {
			return git.ResolveAbs(".")
		}
		return git.ResolvePath(target)
	}
	return git.ResolveRoot(explicitCwd)
}

func renderInstallResult(stdout, stderr io.Writer, result install.Result) {
	for _, event := range result.Events {
		switch event.Kind {
		case install.EventOK:
			output.OKLine(stdout, event.Text)
		case install.EventDry:
			output.DryLine(stdout, event.Text)
		case install.EventNote:
			output.NoteLine(stdout, event.Text)
		}
	}
	if result.ExitCode != 0 {
		output.Block(stderr, result.Reason, result.Action)
		return
	}
	if result.Raw != "" {
		output.Raw(stdout, result.Raw)
	}
}

func installCommand(explicitCwd string, args []string, stdout, stderr io.Writer) int {
	options := install.Options{Agent: "none"}
	target := "."
	for index := 0; index < len(args); index++ {
		arg := args[index]
		switch {
		case arg == "-h" || arg == "--help":
			printHelp(stdout)
			return 0
		case arg == "--dry-run":
			options.DryRun = true
		case arg == "--print":
			options.PrintOnly = true
		case arg == "--target" || strings.HasPrefix(arg, "--target="):
			value, ok := splitFlagValue(arg, "--target", args, &index)
			if !ok {
				return usage(stderr, "argument --target: expected one argument")
			}
			target = value
		case arg == "--agent" || strings.HasPrefix(arg, "--agent="):
			value, ok := splitFlagValue(arg, "--agent", args, &index)
			if !ok {
				return usage(stderr, "argument --agent: expected one argument")
			}
			switch value {
			case "none", "claude", "pi":
				options.Agent = value
			default:
				return usage(stderr, fmt.Sprintf(
					"argument --agent: invalid choice: %s (choose from 'none', 'claude', 'pi')",
					quote(value),
				))
			}
		default:
			return usage(stderr, "unrecognized arguments: "+arg)
		}
	}
	root := resolveInstallRoot(explicitCwd, target)
	result := install.Install(root, options)
	renderInstallResult(stdout, stderr, result)
	return result.ExitCode
}

type handoffRotatePayload struct {
	HeadSHA     string  `json:"head_sha"`
	Branch      string  `json:"branch"`
	Rotated     bool    `json:"rotated"`
	HandoffPath string  `json:"handoff_path"`
	PrevPath    *string `json:"prev_path"`
}

func handoffCommand(explicitCwd string, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		return usage(stderr, "the following arguments are required: handoff_action")
	}
	action := args[0]
	if action == "-h" || action == "--help" {
		printHelp(stdout)
		return 0
	}
	rest := args[1:]
	switch action {
	case "rotate":
		target, jsonOutput, code, proceed := parseRotateArgs(rest, stdout, stderr)
		if !proceed {
			return code
		}
		result := handoff.Rotate(handoff.Options{ExplicitCwd: explicitCwd, Target: target})
		if result.ExitCode != 0 {
			output.Block(stderr, result.Reason, result.Action)
			return 1
		}
		if jsonOutput {
			payload := handoffRotatePayload{
				HeadSHA:     result.HeadSHA,
				Branch:      result.Branch,
				Rotated:     result.Rotated,
				HandoffPath: handoff.HandoffRel,
				PrevPath:    result.PrevPath,
			}
			_ = output.JSONPretty(stdout, payload)
			return 0
		}
		fmt.Fprintf(stdout, "head_sha: %s\n", result.HeadSHA)
		fmt.Fprintf(stdout, "branch: %s\n", result.Branch)
		fmt.Fprintf(stdout, "rotated: %t\n", result.Rotated)
		return 0
	case "verify":
		target, code, proceed := parseVerifyArgs(rest, stdout, stderr)
		if !proceed {
			return code
		}
		result := handoff.Verify(handoff.Options{ExplicitCwd: explicitCwd, Target: target})
		if result.ExitCode != 0 {
			output.BlockLine(stderr, result.Reason)
			for _, issue := range result.Issues {
				output.FindingLine(stderr, issue)
			}
			output.NextLine(stderr, result.Action)
			return 1
		}
		output.PassLine(stdout, result.Pass)
		return 0
	default:
		return usage(stderr, fmt.Sprintf(
			"argument handoff_action: invalid choice: %s (choose from 'rotate', 'verify')",
			quote(action),
		))
	}
}

func parseRotateArgs(args []string, stdout, stderr io.Writer) (string, bool, int, bool) {
	target := "."
	jsonOutput := false
	for index := 0; index < len(args); index++ {
		arg := args[index]
		switch {
		case arg == "-h" || arg == "--help":
			printHelp(stdout)
			return target, jsonOutput, 0, false
		case arg == "--json":
			jsonOutput = true
		case arg == "--target" || strings.HasPrefix(arg, "--target="):
			value, ok := splitFlagValue(arg, "--target", args, &index)
			if !ok {
				return target, jsonOutput, usage(stderr, "argument --target: expected one argument"), false
			}
			target = value
		default:
			return target, jsonOutput, usage(stderr, "unrecognized arguments: "+arg), false
		}
	}
	return target, jsonOutput, 0, true
}

func parseVerifyArgs(args []string, stdout, stderr io.Writer) (string, int, bool) {
	target := "."
	for index := 0; index < len(args); index++ {
		arg := args[index]
		switch {
		case arg == "-h" || arg == "--help":
			printHelp(stdout)
			return target, 0, false
		case arg == "--target" || strings.HasPrefix(arg, "--target="):
			value, ok := splitFlagValue(arg, "--target", args, &index)
			if !ok {
				return target, usage(stderr, "argument --target: expected one argument"), false
			}
			target = value
		default:
			return target, usage(stderr, "unrecognized arguments: "+arg), false
		}
	}
	return target, 0, true
}
