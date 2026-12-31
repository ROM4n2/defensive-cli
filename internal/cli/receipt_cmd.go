package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/ROM4n2/defensive-cli/v5/internal/output"
	"github.com/ROM4n2/defensive-cli/v5/internal/receiptview"
)

// receiptCommand parses `dfs-cli receipt` flags and renders the read-only
// receipt export. It never runs tests and never writes a receipt.
func receiptCommand(explicitCwd string, args []string, stdout, stderr io.Writer) int {
	markdown := false
	jsonFlag := false
	noTree := false
	format := ""
	hasFormat := false
	for index := 0; index < len(args); index++ {
		arg := args[index]
		switch {
		case arg == "-h" || arg == "--help":
			printReceiptHelp(stdout)
			return 0
		case arg == "--markdown":
			markdown = true
		case arg == "--json":
			if jsonFlag {
				return usage(stderr, "duplicate --json")
			}
			jsonFlag = true
		case arg == "--no-tree":
			if noTree {
				return usage(stderr, "duplicate --no-tree")
			}
			noTree = true
		case arg == "--format" || strings.HasPrefix(arg, "--format="):
			value, ok := splitFlagValue(arg, "--format", args, &index)
			if !ok {
				return usage(stderr, "argument --format: expected one argument")
			}
			format = value
			hasFormat = true
		default:
			return usage(stderr, "unrecognized arguments: "+arg)
		}
	}
	resolvedFormat := receiptview.FormatText
	if hasFormat {
		parsed, err := receiptview.FormatFlag(format)
		if err != nil {
			return usage(stderr, "argument --format: "+err.Error())
		}
		resolvedFormat = parsed
	}
	if jsonFlag && markdown {
		return usage(stderr, "--json cannot be combined with --markdown")
	}
	if jsonFlag && hasFormat && resolvedFormat != receiptview.FormatJSON {
		return usage(stderr, "--json conflicts with --format "+format)
	}
	if markdown && hasFormat && resolvedFormat != receiptview.FormatMarkdown {
		return usage(stderr, "--markdown conflicts with --format "+format)
	}
	if jsonFlag {
		resolvedFormat = receiptview.FormatJSON
	} else if markdown {
		resolvedFormat = receiptview.FormatMarkdown
	}
	result := receiptview.Show(receiptview.Options{ExplicitCwd: explicitCwd, Format: resolvedFormat, NoTree: noTree, Version: version})
	if result.ExitCode != 0 {
		output.Block(stderr, result.Reason, result.Action)
		return 1
	}
	fmt.Fprint(stdout, result.Text)
	return 0
}
