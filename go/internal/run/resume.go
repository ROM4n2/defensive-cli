package run

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/ROM4n2/defensive-cli/go/internal/engine"
	"github.com/ROM4n2/defensive-cli/go/internal/git"
	"github.com/ROM4n2/defensive-cli/go/internal/process"
	"github.com/ROM4n2/defensive-cli/go/internal/receipt"
	"github.com/ROM4n2/defensive-cli/go/internal/reuse"
	"github.com/ROM4n2/defensive-cli/go/internal/storage"
	"github.com/ROM4n2/defensive-cli/go/internal/testplan"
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

// progressInterval matches the v4.5.0 heartbeat interval until SPEC 03 numeric budgets are approved.
var progressInterval = 10 * time.Second

func emitProgress(options Options, event ProgressEvent) {
	if options.OnProgress != nil {
		options.OnProgress(event)
	}
}

func withHeartbeat(request process.Request, options Options, argv []string) process.Request {
	if options.OnProgress == nil || progressInterval <= 0 {
		return request
	}
	request.Heartbeat = progressInterval
	request.OnHeartbeat = func(heartbeat process.Heartbeat) {
		options.OnProgress(ProgressEvent{
			Kind: ProgressHeartbeat, Argv: append([]string(nil), heartbeat.Argv...),
			Elapsed: heartbeat.Elapsed, Idle: heartbeat.Idle,
			LastOutput: heartbeat.LastOutput, HasOutput: heartbeat.HasOutput,
		})
	}
	return request
}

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
	env := engine.SpawnEnv(root, argv, os.Environ())
	proc, startErr := process.Run(ctx, withHeartbeat(process.Request{Argv: argv, Dir: root, Env: env, Timeout: requestTimeout}, options, argv))
	if startErr != nil {
		result := startFailure(startErr)
		return process.Result{}, &result
	}
	tail := proc.Stdout + proc.Stderr
	switch proc.Outcome {
	case process.OutcomeTimedOut:
		result := timeoutBlocked(tail, timeout, proc.CleanupError)
		return proc, &result
	case process.OutcomeCanceled:
		reason := "run: canceled; no new receipt was issued."
		if proc.CleanupError != nil {
			reason += " Process-tree cleanup incomplete: " + proc.CleanupError.Error() + "."
		}
		result := blockedWithTail(tail, reason, "re-run `dfs-cli run` when ready.")
		return proc, &result
	}
	if proc.CleanupError != nil {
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

func isRegularFile(root, rel string) bool {
	info, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel)))
	return err == nil && info.Mode().IsRegular()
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

func buildGoShards(ctx context.Context, root string, plan testplan.Plan, timeout time.Duration, deadline time.Time, options Options) ([]shard, *Result) {
	modules := testplan.GoModuleDirs(root)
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

func consumeLegacyProgress(path, treeHash string, command, trusted []string, evidence map[string]int) error {
	if len(trusted) == 0 {
		return storage.ClearProgress(path)
	}
	return storage.SaveProgress(path, storage.ProgressRecord{
		SchemaVersion: reuse.ProgressSchemaVersion,
		TreeHash:      treeHash,
		Command:       command,
		Completed:     trusted,
		Evidence:      evidence,
	})
}

func runWithResume(ctx context.Context, root string, plan testplan.Plan, initialTree string, timeout time.Duration, deadline time.Time, engineName string, baseCommand []string, changes []testplan.Change, options Options) Result {
	var (
		shards  []shard
		failure *Result
	)
	if engineName == "go" {
		shards, failure = buildGoShards(ctx, root, plan, timeout, deadline, options)
	} else {
		shards, failure = buildPytestShards(ctx, root, plan, baseCommand, changes, timeout, deadline, options)
	}
	if failure != nil {
		return *failure
	}
	if len(shards) == 0 {
		reason := "pytest collected nothing"
		if engineName == "go" {
			reason = "go test found no test files"
		}
		return blockedWithTail(
			"",
			"run: zero test cases executed — "+reason+".",
			"point the target at real tests; an empty run is not a pass.",
		)
	}
	shardIDs := make([]string, 0, len(shards))
	for _, item := range shards {
		shardIDs = append(shardIDs, item.ID)
	}
	trusted := []string{}
	trustedSet := map[string]bool{}
	evidence := map[string]int{}
	gitDir, hasGitDir := git.Dir(root)
	progressPath := ""
	if hasGitDir {
		progressPath = storage.ProgressPath(gitDir)
		if record, ok := storage.LoadProgress(progressPath); ok {
			progress := reuse.Progress{
				SchemaVersion: record.SchemaVersion, TreeHash: record.TreeHash,
				Command: record.Command, Completed: record.Completed, Evidence: record.Evidence,
			}
			selectedTrusted, selectedRecheck, _, matched := reuse.SelectResume(progress, initialTree, plan.Argv, shardIDs)
			if matched {
				for _, id := range selectedTrusted {
					trusted = append(trusted, id)
					trustedSet[id] = true
					evidence[id] = progress.Evidence[id]
				}
				if len(selectedRecheck) > 0 {
					if err := consumeLegacyProgress(progressPath, initialTree, plan.Argv, trusted, evidence); err != nil {
						return blockedWithTail(
							"",
							"run: could not rewrite legacy resume progress — "+err.Error()+".",
							"check permissions on the Git directory, then re-run `dfs-cli run`.",
						)
					}
				}
			}
		}
	}
	completed := append([]string{}, trusted...)
	pending := make([]shard, 0, len(shards)-len(trusted))
	for _, item := range shards {
		if !trustedSet[item.ID] {
			pending = append(pending, item)
		}
	}
	if len(completed) > 0 {
		emitProgress(options, ProgressEvent{
			Kind: ProgressResumeSkipped, ShardIDs: append([]string(nil), completed...),
			Completed: len(completed), Total: len(shards),
		})
	}
	results := make([]shardResult, 0, len(pending))
	timedOut := false
	for _, item := range pending {
		requestTimeout := time.Duration(0)
		if timeout > 0 {
			remaining := time.Until(deadline)
			if remaining <= 0 {
				timedOut = true
				break
			}
			requestTimeout = remaining
		}
		env := engine.SpawnEnv(root, item.Argv, os.Environ())
		proc, startErr := process.Run(ctx, withHeartbeat(process.Request{Argv: item.Argv, Dir: root, Env: env, Timeout: requestTimeout}, options, item.Argv))
		if startErr != nil {
			return startFailure(startErr)
		}
		if proc.Outcome == process.OutcomeTimedOut {
			results = append(results, shardResult{Shard: item, Proc: proc})
			timedOut = true
			break
		}
		if proc.Outcome == process.OutcomeCanceled {
			results = append(results, shardResult{Shard: item, Proc: proc})
			reason := "run: canceled; no new receipt was issued."
			if proc.CleanupError != nil {
				reason += " Process-tree cleanup incomplete: " + proc.CleanupError.Error() + "."
			}
			return blockedWithTail(combineShardResults(results), reason, "re-run `dfs-cli run` when ready.")
		}
		if proc.CleanupError != nil {
			results = append(results, shardResult{Shard: item, Proc: proc})
			return blockedWithTail(
				combineShardResults(results),
				"run: process-tree cleanup incomplete — "+proc.CleanupError.Error()+".",
				"check for leftover test processes, then re-run `dfs-cli run`.",
			)
		}
		results = append(results, shardResult{Shard: item, Proc: proc})
		if proc.ExitCode == 0 {
			count := engine.PositiveCount(engineName, proc.Stdout+proc.Stderr)
			if count > 0 {
				completed = append(completed, item.ID)
				evidence[item.ID] = count
				if hasGitDir {
					_ = storage.SaveProgress(progressPath, storage.ProgressRecord{
						SchemaVersion: reuse.ProgressSchemaVersion, TreeHash: initialTree,
						Command: plan.Argv, Completed: completed, Evidence: evidence,
					})
				}
				emitProgress(options, ProgressEvent{
					Kind: ProgressShardPassed, ShardID: item.ID, Completed: len(completed), Total: len(shards),
				})
			}
		}
	}
	if timedOut {
		combined := combineShardResults(results)
		doneSet := map[string]bool{}
		for _, id := range completed {
			doneSet[id] = true
		}
		pendingIDs := []string{}
		for _, item := range shards {
			if !doneSet[item.ID] {
				pendingIDs = append(pendingIDs, item.ID)
			}
		}
		emitProgress(options, ProgressEvent{
			Kind: ProgressShardsCompleted, ShardIDs: append([]string(nil), completed...),
			Completed: len(completed), Total: len(shards),
		})
		emitProgress(options, ProgressEvent{
			Kind: ProgressShardsPending, ShardIDs: pendingIDs,
			Completed: len(completed), Total: len(shards),
		})
		reason := fmt.Sprintf("run: soft timeout after %s — %d/%d shard(s) completed.", formatTimeout(timeout), len(completed), len(shards))
		for _, item := range results {
			if item.Proc.CleanupError != nil {
				reason += " Process-tree cleanup incomplete: " + item.Proc.CleanupError.Error() + "."
				break
			}
		}
		action := fmt.Sprintf("re-run `dfs-cli run` to resume the %d remaining shard(s); raise `[tests].run_timeout_s` or split large shards.", len(pendingIDs))
		return blockedWithTail(combined, reason, action)
	}
	combined, exitCode := combineShardResultsWithCode(results)
	failedShards := []string{}
	for _, item := range results {
		if item.Proc.ExitCode != 0 {
			failedShards = append(failedShards, item.Shard.ID)
		}
	}
	evidenceTotal := 0
	for _, count := range evidence {
		if count > 0 {
			evidenceTotal += count
		}
	}
	emptyReason := engine.EmptyRunReason(engineName, combined)
	if evidenceTotal > 0 {
		emptyReason = ""
	} else if emptyReason == "" && exitCode == 0 {
		emptyReason = engine.NoPositiveEvidenceReason
	}
	if emptyReason != "" {
		action := "point the target at real tests; an empty run is not a pass."
		return blockedWithTail(
			combined,
			fmt.Sprintf("run: zero test cases executed — %s.", emptyReason),
			action,
		)
	}
	invocationName := "dfs-cli run"
	if plan.Label != "all" {
		invocationName += " " + plan.Label
	}
	if exitCode != 0 {
		reason := fmt.Sprintf("run: `%s` exited %d.", strings.Join(plan.Argv, " "), exitCode)
		if len(failedShards) > 0 {
			reason = fmt.Sprintf("run: test shard(s) failed: %s (exit %d).", strings.Join(failedShards, ", "), exitCode)
		}
		return blockedWithTail(combined, reason, fmt.Sprintf("fix the failure above, then re-run `%s`.", invocationName))
	}
	finalTree, ok := git.WorktreeTreeHash(root)
	if !ok {
		return blockedWithTail(
			combined,
			"run: cannot compute the worktree tree hash.",
			"check that `git add -A` / `git write-tree` work in this repo.",
		)
	}
	verdict := receipt.Decide(exitCode, emptyReason, false, initialTree, finalTree)
	switch verdict.Kind {
	case receipt.VerdictTreeChanged:
		return blockedWithTail(
			combined,
			"run: worktree changed while tests were running; no new receipt was issued.",
			fmt.Sprintf("stop concurrent edits or tracked output writes, then re-run `%s`.", invocationName),
		)
	case receipt.VerdictRecordPass:
		if _, failure := recordPass(root, initialTree, plan.Label, "", combined, nowUTC()); failure != nil {
			return *failure
		}
		if hasGitDir {
			_ = storage.ClearProgress(progressPath)
		}
		return Result{ExitCode: 0, Kind: KindVerified, Tail: combined, Scope: plan.Label, TreeHash: initialTree}
	default:
		return blockedWithTail(combined, "run: unexpected receipt verdict.", "re-run `dfs-cli run`.")
	}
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
		stdout.WriteString(item.Proc.Stdout)
		if item.Proc.Stderr != "" {
			stderr.WriteString(header)
			stderr.WriteString(item.Proc.Stderr)
		}
	}
	return stdout.String() + stderr.String(), exitCode
}
