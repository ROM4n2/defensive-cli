package cli

import (
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/ROM4n2/defensive-cli/v5/internal/check"
	"github.com/ROM4n2/defensive-cli/v5/internal/output"
)

type hookRetry struct {
	Decision string `json:"decision"`
	Reason   string `json:"reason"`
}

type hookStop struct {
	Continue      bool   `json:"continue"`
	StopReason    string `json:"stopReason"`
	SystemMessage string `json:"systemMessage"`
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
			printCheckHelp(stdout)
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
