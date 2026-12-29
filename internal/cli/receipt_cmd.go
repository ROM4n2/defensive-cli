package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/ROM4n2/defensive-cli/internal/output"
	"github.com/ROM4n2/defensive-cli/internal/receiptview"
)

// receiptCommand parses `dfs-cli receipt` flags and renders the read-only
// receipt export. It never runs tests and never writes a receipt.
func receiptCommand(explicitCwd string, args []string, stdout, stderr io.Writer) int {
	markdown := false
	format := ""
	for index := 0; index < len(args); index++ {
		arg := args[index]
		switch {
		case arg == "-h" || arg == "--help":
			printReceiptHelp(stdout)
			return 0
		case arg == "--markdown":
			markdown = true
		case arg == "--format" || strings.HasPrefix(arg, "--format="):
			value, ok := splitFlagValue(arg, "--format", args, &index)
			if !ok {
				return usage(stderr, "argument --format: expected one argument")
			}
			format = value
		default:
			return usage(stderr, "unrecognized arguments: "+arg)
		}
	}
	if format != "" {
		parsed, err := receiptview.FormatFlag(format)
		if err != nil {
			return usage(stderr, "argument --format: "+err.Error())
		}
		markdown = parsed
	}
	result := receiptview.Show(receiptview.Options{ExplicitCwd: explicitCwd, Markdown: markdown, Version: version})
	if result.ExitCode != 0 {
		output.Block(stderr, result.Reason, result.Action)
		return 1
	}
	fmt.Fprint(stdout, result.Text)
	return 0
}
