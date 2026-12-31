package run

import (
	"strconv"
	"strings"

	"github.com/ROM4n2/defensive-cli/v5/internal/config"
	"github.com/ROM4n2/defensive-cli/v5/internal/engine"
)

func applyRunFilter(root, engineName string, argv []string, pattern string) ([]string, *Result) {
	detected := ""
	if engineName == "node" {
		info := config.DetectNodeRunner(root)
		if !info.Ambiguous && info.ScriptMatched && (info.Runner == "vitest" || info.Runner == "jest" || info.Runner == "node --test") {
			detected = info.Runner
		}
	}
	filtered, err := engine.ApplyFilter(argv, pattern, detected)
	if err != nil {
		result := blocked("run: "+err.Error(), "pass a valid --filter pattern for a supported engine (go test, pytest, vitest, jest, node --test), or run the native test command directly.")
		return nil, &result
	}
	return filtered, nil
}

func runInvocationName(options Options, label string) string {
	cmd := "dfs-cli run"
	if options.Filter != "" {
		if options.Target != nil && *options.Target != "" {
			cmd += " " + *options.Target
		}
		if strings.ContainsAny(options.Filter, " \t") {
			return cmd + " --filter " + strconv.Quote(options.Filter)
		}
		return cmd + " --filter " + options.Filter
	}
	if label != "all" {
		cmd += " " + label
	}
	return cmd
}
