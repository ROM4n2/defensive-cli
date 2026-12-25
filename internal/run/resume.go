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
	"sync/atomic"
	"time"

	"github.com/ROM4n2/defensive-cli/internal/engine"
	"github.com/ROM4n2/defensive-cli/internal/git"
	"github.com/ROM4n2/defensive-cli/internal/process"
	"github.com/ROM4n2/defensive-cli/internal/receipt"
	"github.com/ROM4n2/defensive-cli/internal/storage"
	"github.com/ROM4n2/defensive-cli/internal/testplan"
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
	request.Preview = options.previewPolicy.preview(argv)
	var stalledRecorded atomic.Bool
	request.OnHeartbeat = func(heartbeat process.Heartbeat) {
		if heartbeat.HasOutput && heartbeat.Idle >= runHeartbeatStalledThreshold {
			if stalledRecorded.CompareAndSwap(false, true) {
				detail := fmt.Sprintf("stalled %.1fs on %s", heartbeat.Idle.Seconds(), heartbeat.LastOutput)
				recordRunEventForRoot(request.Dir, storage.CLIEventHeartbeatStalled, options.Version, detail)
			}
		} else {
			stalledRecorded.Store(false)
		}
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
	gitDir, hasGitDir := git.Dir(root)
	progressPath := ""
	if hasGitDir {
		progressPath = storage.ProgressPath(gitDir)
	}
	progress, err := openResumeProgress(options.store, progressPath, hasGitDir, initialTree, plan.Argv, shardIDs)
	if err != nil {
		return blockedWithTail(
			"",
			"run: could not rewrite legacy resume progress — "+err.Error()+".",
			"check permissions on the Git directory, then re-run `dfs-cli run`.",
		)
	}
	trusted := progress.trustedIDs()
	trustedSet := map[string]bool{}
	for _, id := range trusted {
		trustedSet[id] = true
	}
	pending := make([]shard, 0, len(shards)-len(trusted))
	for _, item := range shards {
		if !trustedSet[item.ID] {
			pending = append(pending, item)
		}
	}
	if len(trusted) > 0 {
		emitProgress(options, ProgressEvent{
			Kind: ProgressResumeSkipped, ShardIDs: append([]string(nil), trusted...),
			Completed: progress.completedCount(), Total: len(shards),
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
		argv := scopeRecoveryTestCommand(options, item.Argv)
		env := engine.SpawnEnv(root, argv, os.Environ())
		proc, startErr := process.Run(ctx, withHeartbeat(process.Request{Argv: argv, Dir: root, Env: env, Timeout: requestTimeout}, options, argv))
		if startErr != nil {
			result := startFailure(startErr)
			progress.verifySaved()
			if extra := progress.degradedReason(); extra != "" {
				result.Reason += extra
				result.Action = progress.cancelAction(result.Action)
				result.Recovery = progress.recovery(true)
			}
			return result
		}
		if proc.Outcome == process.OutcomeTimedOut {
			if proc.CleanupError != nil {
				recordCleanupIncomplete(root, options.Version, proc.CleanupError)
			}
			results = append(results, shardResult{Shard: item, Proc: proc})
			timedOut = true
			break
		}
		if proc.Outcome == process.OutcomeCanceled {
			results = append(results, shardResult{Shard: item, Proc: proc})
			progress.verifySaved()
			reason := "run: canceled; no new receipt was issued."
			if proc.CleanupError != nil {
				recordCleanupIncomplete(root, options.Version, proc.CleanupError)
				reason += " Process-tree cleanup incomplete: " + proc.CleanupError.Error() + "."
			}
			if extra := progress.degradedReason(); extra != "" {
				reason += extra
			}
			result := blockedWithTail(combineShardResults(results), reason, progress.cancelAction("re-run `dfs-cli run` when ready."))
			result.Recovery = progress.recovery(true)
			return result
		}
		if proc.CleanupError != nil {
			recordCleanupIncomplete(root, options.Version, proc.CleanupError)
			results = append(results, shardResult{Shard: item, Proc: proc})
			progress.verifySaved()
			reason := "run: process-tree cleanup incomplete — " + proc.CleanupError.Error() + "."
			if extra := progress.degradedReason(); extra != "" {
				reason += extra
			}
			result := blockedWithTail(
				combineShardResults(results), reason,
				progress.cancelAction("check for leftover test processes, then re-run `dfs-cli run`."),
			)
			result.Recovery = progress.recovery(true)
			return result
		}
		if failure := scopeRecoveryCacheFailure(options, proc); failure != nil {
			progress.verifySaved()
			failure.Recovery = progress.recovery(true)
			return *failure
		}
		results = append(results, shardResult{Shard: item, Proc: proc})
		if proc.ExitCode == 0 {
			count := shardPositiveEvidence(engineName, proc)
			if count > 0 {
				progress.recordPassed(item.ID, count)
				emitProgress(options, ProgressEvent{
					Kind: ProgressShardPassed, ShardID: item.ID, Completed: progress.completedCount(), Total: len(shards),
				})
			}
		}
	}
	if timedOut {
		combined := combineShardResults(results)
		progress.verifySaved()
		completedIDs := progress.completedIDs()
		emitProgress(options, ProgressEvent{
			Kind: ProgressShardsCompleted, ShardIDs: append([]string(nil), completedIDs...),
			Completed: len(completedIDs), Total: len(shards),
		})
		emitProgress(options, ProgressEvent{
			Kind: ProgressShardsPending, ShardIDs: progress.recheckIDs(),
			Completed: len(completedIDs), Total: len(shards),
		})
		reason := fmt.Sprintf("run: soft timeout after %s — %d/%d shard(s) completed.", formatTimeout(timeout), len(completedIDs), len(shards))
		for _, item := range results {
			if item.Proc.CleanupError != nil {
				reason += " Process-tree cleanup incomplete: " + item.Proc.CleanupError.Error() + "."
				break
			}
		}
		if extra := progress.degradedReason(); extra != "" {
			reason += extra
		}
		result := blockedWithTail(combined, reason, progress.timeoutAction(timeout))
		result.Recovery = progress.recovery(true)
		return result
	}
	combined, exitCode := combineShardResultsWithCode(results)
	failedShards := []string{}
	for _, item := range results {
		if item.Proc.ExitCode != 0 {
			failedShards = append(failedShards, item.Shard.ID)
		}
	}
	emptyReason := resumeEmptyReason(engineName, combined, results, progress.positiveEvidence(), exitCode)
	if emptyReason != "" {
		progress.verifySaved()
		action := "point the target at real tests; an empty run is not a pass."
		result := blockedWithTail(
			combined,
			fmt.Sprintf("run: zero test cases executed — %s.", emptyReason),
			action,
		)
		if extra := progress.degradedReason(); extra != "" {
			result.Reason += extra
		}
		result.Recovery = progress.recovery(false)
		return result
	}
	invocationName := "dfs-cli run"
	if plan.Label != "all" {
		invocationName += " " + plan.Label
	}
	if exitCode != 0 {
		progress.verifySaved()
		reason := fmt.Sprintf("run: `%s` exited %d.", strings.Join(plan.Argv, " "), exitCode)
		if len(failedShards) > 0 {
			reason = fmt.Sprintf("run: test shard(s) failed: %s (exit %d).", strings.Join(failedShards, ", "), exitCode)
		}
		if extra := progress.degradedReason(); extra != "" {
			reason += extra
		}
		result := blockedWithTail(combined, reason, progress.failureAction())
		result.Recovery = progress.recovery(true)
		return result
	}
	finalTree, ok := git.WorktreeTreeHash(root)
	if !ok {
		progress.verifySaved()
		reason := "run: cannot compute the worktree tree hash."
		if extra := progress.degradedReason(); extra != "" {
			reason += extra
		}
		result := blockedWithTail(
			combined, reason,
			"check that `git add -A` / `git write-tree` work in this repo.",
		)
		result.Recovery = progress.recovery(true)
		return result
	}
	verdict := receipt.Decide(exitCode, emptyReason, false, initialTree, finalTree)
	switch verdict.Kind {
	case receipt.VerdictTreeChanged:
		progress.verifySaved()
		reason := "run: worktree changed while tests were running; no new receipt was issued."
		if extra := progress.degradedReason(); extra != "" {
			reason += extra
		}
		result := changedTreeResult(
			combined, reason,
			fmt.Sprintf("stop concurrent edits or tracked output writes, then re-run `%s`.", invocationName),
		)
		result.Recovery = progress.recovery(true)
		return result
	case receipt.VerdictRecordPass:
		if _, failure := recordPass(root, initialTree, plan.Label, "", combined, nowUTC()); failure != nil {
			result := *failure
			progress.verifySaved()
			if extra := progress.degradedReason(); extra != "" {
				result.Reason += extra
			}
			result.Recovery = progress.recovery(false)
			return result
		}
		progress.clear()
		result := Result{ExitCode: 0, Kind: KindVerified, Tail: combined, Scope: plan.Label, TreeHash: initialTree}
		result.Recovery = progress.recovery(false)
		return result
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
		stdout.WriteString(displayStdout(item.Proc))
		if item.Proc.Stderr != "" {
			stderr.WriteString(header)
			stderr.WriteString(item.Proc.Stderr)
		}
	}
	return stdout.String() + stderr.String(), exitCode
}
