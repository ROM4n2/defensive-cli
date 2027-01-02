package run

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/ROM4n2/defensive-cli/v5/internal/config"
	"github.com/ROM4n2/defensive-cli/v5/internal/engine"
	"github.com/ROM4n2/defensive-cli/v5/internal/process"
	"github.com/ROM4n2/defensive-cli/v5/internal/testplan"
)

type shard struct {
	ID     string
	Argv   []string
	Header string
}

type shardResult struct {
	Shard shard
	Proc  process.Result
}

var ansiPattern = regexp.MustCompile(`\x1b\[[0-9;]*m`)

func startFailure(startErr error) Result {
	var typed *process.StartError
	if errors.As(startErr, &typed) && typed.NotFound {
		return blocked(
			fmt.Sprintf("run: test engine '%s' is not on PATH", typed.Argv0),
			"install it, or fix the configured command in .dfs.toml.",
		)
	}
	return blocked(
		"run: could not start the test engine — "+startErr.Error(),
		"fix the configured command in .dfs.toml and re-run.",
	)
}

func spawnDiscovery(ctx context.Context, root string, argv []string, timeout time.Duration, deadline time.Time, options Options) (process.Result, *Result) {
	requestTimeout := time.Duration(0)
	if timeout > 0 {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			result := timeoutBlocked("", timeout, nil)
			return process.Result{}, &result
		}
		requestTimeout = remaining
	}
	env := engine.SpawnEnv(root, argv, options.baseEnv())
	proc, startErr := process.Run(ctx, withHeartbeat(process.Request{Argv: argv, Dir: root, Env: env, Timeout: requestTimeout}, options, argv))
	if startErr != nil {
		result := startFailure(startErr)
		return process.Result{}, &result
	}
	tail := proc.Stdout + proc.Stderr
	switch proc.Outcome {
	case process.OutcomeTimedOut:
		recordCleanupIncomplete(root, options.Version, proc.CleanupError)
		result := timeoutBlocked(tail, timeout, proc.CleanupError)
		return proc, &result
	case process.OutcomeCanceled:
		reason := "run: canceled; no new receipt was issued."
		if proc.CleanupError != nil {
			recordCleanupIncomplete(root, options.Version, proc.CleanupError)
			reason += " Process-tree cleanup incomplete: " + proc.CleanupError.Error() + "."
		}
		result := blockedWithTail(tail, reason, "re-run `dfs-cli run` when ready.")
		return proc, &result
	}
	if proc.CleanupError != nil {
		recordCleanupIncomplete(root, options.Version, proc.CleanupError)
		result := blockedWithTail(
			tail,
			"run: process-tree cleanup incomplete — "+proc.CleanupError.Error()+".",
			"check for leftover test processes, then re-run `dfs-cli run`.",
		)
		return proc, &result
	}
	return proc, nil
}

func discoveryFailed(proc process.Result, argv []string) Result {
	reason := fmt.Sprintf("run: `%s` exited %d during test discovery.", strings.Join(argv, " "), proc.ExitCode)
	return blockedWithTail(proc.Stdout+proc.Stderr, reason, "fix the discovery error above, then re-run `dfs-cli run`.")
}

func repeatFlag(token string, char byte) bool {
	if len(token) < 2 || token[0] != '-' {
		return false
	}
	for index := 1; index < len(token); index++ {
		if token[index] != char {
			return false
		}
	}
	return true
}

func pytestCollectArgv(argv []string) []string {
	cleaned := make([]string, 0, len(argv)+2)
	for _, token := range argv {
		if token == "--quiet" || token == "--verbose" || repeatFlag(token, 'q') || repeatFlag(token, 'v') {
			continue
		}
		cleaned = append(cleaned, token)
	}
	return append(cleaned, "--collect-only", "-q")
}

func pythonReprString(value string) string {
	quote := byte('\'')
	if strings.Contains(value, "'") && !strings.Contains(value, "\"") {
		quote = '"'
	}
	var builder strings.Builder
	builder.WriteByte(quote)
	for _, char := range value {
		switch char {
		case '\\':
			builder.WriteString(`\\`)
		case '\n':
			builder.WriteString(`\n`)
		case '\r':
			builder.WriteString(`\r`)
		case '\t':
			builder.WriteString(`\t`)
		default:
			if char == rune(quote) {
				builder.WriteByte('\\')
			}
			builder.WriteRune(char)
		}
	}
	builder.WriteByte(quote)
	return builder.String()
}

func parsePytestNodeIDs(output, root string) ([]string, *Result) {
	shards := []string{}
	for _, line := range strings.Split(output, "\n") {
		clean := strings.TrimSpace(ansiPattern.ReplaceAllString(line, ""))
		index := strings.Index(clean, "::")
		if index < 0 {
			continue
		}
		rawPath := strings.TrimSpace(clean[:index])
		rel, err := testplan.ValidateTarget(root, rawPath, "")
		if err != nil {
			message := err.Error()
			var typed *testplan.TargetError
			if errors.As(err, &typed) {
				message = typed.Message
			}
			reason := fmt.Sprintf("run: cannot map collected pytest item %s to a repository path: %s", pythonReprString(rawPath), message)
			result := blocked(reason, "keep pytest targets inside the repository or set `[tests].resume = false`.")
			return nil, &result
		}
		if !slices.Contains(shards, rel) {
			shards = append(shards, rel)
		}
	}
	return shards, nil
}

func buildPytestShards(ctx context.Context, root string, plan testplan.Plan, baseCommand []string, changes []testplan.Change, timeout time.Duration, deadline time.Time, options Options) ([]shard, *Result) {
	derived := testplan.ChangedTests(changes, "pytest", func(rel string) bool { return isRegularFile(root, rel) })
	if len(derived) > 0 {
		expected := append(append([]string(nil), baseCommand...), derived...)
		if slices.Equal(plan.Argv, expected) && plan.Label == strings.Join(derived, " ") {
			shards := make([]shard, 0, len(derived))
			for _, file := range derived {
				shards = append(shards, shard{
					ID: file, Argv: append(append([]string(nil), baseCommand...), file),
					Header: "pytest shard " + file,
				})
			}
			return shards, nil
		}
	}
	collectArgv := pytestCollectArgv(plan.Argv)
	proc, failure := spawnDiscovery(ctx, root, collectArgv, timeout, deadline, options)
	if failure != nil {
		return nil, failure
	}
	if proc.ExitCode != 0 {
		result := discoveryFailed(proc, collectArgv)
		return nil, &result
	}
	files, failure := parsePytestNodeIDs(proc.Stdout+proc.Stderr, root)
	if failure != nil {
		return nil, failure
	}
	shards := make([]shard, 0, len(files))
	for _, file := range files {
		shards = append(shards, shard{
			ID: file, Argv: append(append([]string(nil), plan.Argv...), file),
			Header: "pytest shard " + file,
		})
	}
	return shards, nil
}

func buildGoShards(ctx context.Context, root string, cfg config.Config, plan testplan.Plan, timeout time.Duration, deadline time.Time, options Options) ([]shard, *Result) {
	modules, _, modFail := resolveGoModules(root, cfg, options)
	if modFail != nil {
		return nil, modFail
	}
	shards := []shard{}
	seen := map[string]bool{}
	for _, module := range modules {
		listArgv := testplan.WithGoDir(
			[]string{plan.Argv[0], "list", "-f", "{{if or .TestGoFiles .XTestGoFiles}}{{.ImportPath}}{{end}}", "./..."},
			module, root,
		)
		proc, failure := spawnDiscovery(ctx, root, listArgv, timeout, deadline, options)
		if failure != nil {
			return nil, failure
		}
		if proc.ExitCode != 0 {
			result := discoveryFailed(proc, listArgv)
			return nil, &result
		}
		for _, line := range strings.Split(proc.Stdout, "\n") {
			pkg := strings.TrimSpace(line)
			if pkg == "" || seen[pkg] {
				continue
			}
			seen[pkg] = true
			testArgv := testplan.WithGoDir(testplan.GoTestArgv(plan.Argv, pkg), module, root)
			shards = append(shards, shard{ID: pkg, Argv: testArgv, Header: "go package " + pkg})
		}
	}
	return shards, nil
}

func combineShardResults(results []shardResult) string {
	combined, _ := combineShardResultsWithCode(results)
	return combined
}

func combineShardResultsWithCode(results []shardResult) (string, int) {
	if len(results) == 0 {
		return "", 0
	}
	passing := make([]shardResult, 0, len(results))
	failing := make([]shardResult, 0)
	for _, item := range results {
		if item.Proc.ExitCode == 0 {
			passing = append(passing, item)
		} else {
			failing = append(failing, item)
		}
	}
	ordered := append(passing, failing...)
	var stdout strings.Builder
	var stderr strings.Builder
	exitCode := 0
	for _, item := range results {
		if item.Proc.ExitCode != 0 && exitCode == 0 {
			exitCode = item.Proc.ExitCode
		}
	}
	for _, item := range ordered {
		header := fmt.Sprintf("== %s ==\n", item.Shard.Header)
		stdout.WriteString(header)
		stdout.WriteString(displayStdout(item.Proc))
		if item.Proc.Stderr != "" {
			stderr.WriteString(header)
			stderr.WriteString(item.Proc.Stderr)
		}
	}
	return stdout.String() + stderr.String(), exitCode
}
