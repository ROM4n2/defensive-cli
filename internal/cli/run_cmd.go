package cli

import (
	"io"
	"strings"

	"github.com/ROM4n2/defensive-cli/v5/internal/output"
)

type runArgs struct {
	target     *string
	filter     string
	acceptance bool
	discover   bool
	fresh      bool
	help       bool
}

func parseRunArgs(args []string, stderr io.Writer) (runArgs, int) {
	var parsed runArgs
	positional := []string{}
	filterSet := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--acceptance":
			parsed.acceptance = true
		case arg == "--discover":
			parsed.discover = true
		case arg == "--fresh":
			parsed.fresh = true
		case arg == "-h" || arg == "--help":
			parsed.help = true
			return parsed, 0
		case arg == "--filter" || strings.HasPrefix(arg, "--filter="):
			if filterSet {
				return parsed, usage(stderr, "--filter may be specified at most once")
			}
			var val string
			if arg == "--filter" {
				if i+1 >= len(args) {
					return parsed, usage(stderr, "--filter requires a pattern")
				}
				i++
				val = args[i]
			} else {
				val = strings.TrimPrefix(arg, "--filter=")
			}
			if strings.TrimSpace(val) == "" {
				return parsed, usage(stderr, "--filter requires a non-empty pattern")
			}
			if strings.HasPrefix(val, "-") {
				return parsed, usage(stderr, "--filter pattern must not start with '-'")
			}
			if strings.ContainsAny(val, "\x00\r\n") {
				return parsed, usage(stderr, "--filter pattern must not contain NUL or newline characters")
			}
			parsed.filter = val
			filterSet = true
		case arg == "-run" || strings.HasPrefix(arg, "-run=") || arg == "-k" || strings.HasPrefix(arg, "-k=") || arg == "-t" || strings.HasPrefix(arg, "-t="):
			output.Block(
				stderr,
				"bad usage: unrecognized arguments: "+arg,
				"use `dfs-cli run [TARGET] --filter <pattern>` for single-test filtering (targeted only, never issues a Stop receipt).",
			)
			return parsed, 1
		case strings.HasPrefix(arg, "-"):
			return parsed, usage(stderr, "unrecognized arguments: "+arg)
		default:
			positional = append(positional, arg)
		}
	}
	if len(positional) > 1 {
		return parsed, usage(stderr, "unrecognized arguments: "+strings.Join(positional[1:], " "))
	}
	if len(positional) == 1 && positional[0] != "" {
		value := positional[0]
		parsed.target = &value
	}
	if parsed.fresh && (parsed.target != nil || parsed.acceptance || parsed.discover || filterSet) {
		return parsed, usage(stderr, "--fresh requires a bare run without target, --filter, --acceptance or --discover")
	}
	if parsed.discover && (parsed.target != nil || parsed.acceptance || filterSet) {
		return parsed, usage(stderr, "--discover cannot be combined with a target, --filter or --acceptance")
	}
	if parsed.acceptance && filterSet {
		return parsed, usage(stderr, "--filter cannot be combined with --acceptance")
	}
	return parsed, 0
}
