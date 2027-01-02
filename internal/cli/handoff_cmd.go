package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/ROM4n2/defensive-cli/v5/internal/handoff"
	"github.com/ROM4n2/defensive-cli/v5/internal/output"
)

type handoffRotatePayload struct {
	HeadSHA     string  `json:"head_sha"`
	Branch      string  `json:"branch"`
	UpdatedAt   string  `json:"updated_at"`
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
		printHandoffHelp(stdout)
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
				UpdatedAt:   result.UpdatedAt,
				Rotated:     result.Rotated,
				HandoffPath: handoff.HandoffRel,
				PrevPath:    result.PrevPath,
			}
			_ = output.JSONPretty(stdout, payload)
			return 0
		}
		fmt.Fprintf(stdout, "head_sha: %s\n", result.HeadSHA)
		fmt.Fprintf(stdout, "branch: %s\n", result.Branch)
		fmt.Fprintf(stdout, "updated_at: %s\n", result.UpdatedAt)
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
			printHandoffHelp(stdout)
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
			printHandoffHelp(stdout)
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
