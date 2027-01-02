package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/ROM4n2/defensive-cli/v5/internal/git"
	"github.com/ROM4n2/defensive-cli/v5/internal/install"
	"github.com/ROM4n2/defensive-cli/v5/internal/output"
)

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
			printInstallHelp(stdout)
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
