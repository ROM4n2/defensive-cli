// Package run orchestrates the run workflow: resolve config/scope, snapshot, execute
// the engine, classify the outcome through receipt rules and persist the decision.
package run

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ROM4n2/defensive-cli/internal/config"
	"github.com/ROM4n2/defensive-cli/internal/engine"
	"github.com/ROM4n2/defensive-cli/internal/git"
	"github.com/ROM4n2/defensive-cli/internal/process"
	"github.com/ROM4n2/defensive-cli/internal/receipt"
	"github.com/ROM4n2/defensive-cli/internal/reuse"
	"github.com/ROM4n2/defensive-cli/internal/storage"
	"github.com/ROM4n2/defensive-cli/internal/testplan"
)

type Options struct {
	Context     context.Context
	ExplicitCwd string
	Target      *string
	Timeout     time.Duration
	Acceptance  bool
	Discover    bool
	Fresh       bool
	OnProgress  func(ProgressEvent)
	store       progressStore
}

type Kind int

const (
	KindVerified Kind = iota
	KindTargeted
	KindBlocked
	KindVerifiedRepository
	KindReused
)

type ProgressKind int

const (
	ProgressResumeSkipped ProgressKind = iota
	ProgressShardPassed
	ProgressShardsCompleted
	ProgressShardsPending
	ProgressHeartbeat
)

// ProgressEvent reports live run progress to the interaction layer.
type ProgressEvent struct {
	Kind       ProgressKind
	ShardID    string
	ShardIDs   []string
	Completed  int
	Total      int
	Argv       []string
	Elapsed    time.Duration
	Idle       time.Duration
	LastOutput string
	HasOutput  bool
}

type Result struct {
	ExitCode int
	Kind     Kind
	Tail     string
	Scope    string
	TreeHash string
	Reason   string
	Action   string
	Notice   string
	Recovery *Recovery
	LogSpill *LogSpill
}

func blocked(reason, action string) Result {
	return Result{ExitCode: 1, Kind: KindBlocked, Reason: reason, Action: action}
}

func blockedWithTail(tail, reason, action string) Result {
	result := blocked(reason, action)
	result.Tail = tail
	return result
}

func resolveRoot(explicit string) string {
	return git.ResolveRoot(explicit)
}

func nowUTC() string {
	return time.Now().UTC().Format("2006-01-02T15:04:05+00:00")
}

func formatTimeout(duration time.Duration) string {
	if duration > 0 && duration%time.Second == 0 {
		return fmt.Sprintf("%ds", int(duration/time.Second))
	}
	return duration.String()
}

type invocation struct {
	Argv  []string
	Label string
}

func Run(options Options) (out Result) {
	root := resolveRoot(options.ExplicitCwd)
	cfg, err := config.Load(root)
	if err != nil {
		var cfgErr *config.ConfigError
		if errors.As(err, &cfgErr) {
			return blocked(
				"run: cannot load .dfs.toml — "+err.Error(),
				"fix .dfs.toml so it parses, then re-run `dfs-cli run`.",
			)
		}
		var unsupported *config.UnsupportedError
		action := "fix .dfs.toml so it parses, then re-run `dfs-cli run`."
		if errors.As(err, &unsupported) {
			action = config.CoverageGapAction
		}
		return blocked("run: "+err.Error(), action)
	}
	defer func() { maybeSpillRunLog(root, cfg, &out) }()
	if options.Acceptance && options.Target != nil {
		return blocked(
			"run: --acceptance cannot be combined with a target.",
			"run `dfs-cli run --acceptance` without a path.",
		)
	}

	base := root
	if options.ExplicitCwd != "" {
		base = testplan.TargetBase(options.ExplicitCwd, root)
	}

	var (
		plan             testplan.Plan
		targeted         bool
		acceptance       = options.Acceptance
		engineName       string
		invocations      []invocation
		flatCommand      []string
		effectiveCommand []string
		changes          []testplan.Change
	)
	if acceptance {
		if len(cfg.AcceptanceCommand) == 0 {
			return blocked(
				"run: no repository acceptance command is configured.",
				"configure `[tests] acceptance_command` in .dfs.toml.",
			)
		}
		plan = testplan.Plan{
			Argv:          append([]string(nil), cfg.AcceptanceCommand...),
			Label:         "--acceptance",
			RecordReceipt: true,
		}
		engineName = engine.For(plan.Argv)
	} else {
		if options.Target == nil && !cfg.TestCommandExplicit && len(cfg.FastCommand) == 0 && !config.HasRootMarker(root) {
			entry := testplan.FlatPytestEntry(
				root, os.Getenv("PYTEST_ADDOPTS"),
				func(files []string) bool { return git.VisibleFiles(root, files) },
			)
			if !entry.Found {
				return blocked("run: "+entry.Reason, entry.NextAction())
			}
			flatCommand = testplan.FlatPytestCommand(cfg.TestCommand)
		}
		if options.Target != nil && !cfg.TestCommandExplicit && len(cfg.FastCommand) == 0 && !config.HasRootMarker(root) {
			scoped, scopedErr := testplan.GoPlanTarget(root, *options.Target, base)
			if scopedErr == nil && testplan.IsScopedGoEntry(root, scoped.Label, scoped.ModuleDir) {
				cfg.TestCommand = []string{"go", "test", "./..."}
			}
		}
		engineName = engine.For(cfg.TestCommand)
		effectiveCommand = cfg.TestCommand
		if flatCommand != nil {
			effectiveCommand = flatCommand
		}
		entries, ok := git.StatusEntries(root)
		if !ok {
			entries = nil
		}
		changes = make([]testplan.Change, 0, len(entries))
		for _, entry := range entries {
			changes = append(changes, testplan.Change{Code: entry.Code, Rel: entry.Rel})
		}
		plan, err = testplan.BuildPlan(testplan.BuildRequest{
			Root:        root,
			TestCommand: cfg.TestCommand,
			FastCommand: cfg.FastCommand,
			EngineName:  engineName,
			Target:      options.Target,
			Base:        base,
			Changed:     changes,
			FileExists: func(rel string) bool {
				info, statErr := os.Stat(filepath.Join(root, filepath.FromSlash(rel)))
				return statErr == nil && info.Mode().IsRegular()
			},
			FlatCommand: flatCommand,
		})
		if err != nil {
			var typed *testplan.TargetError
			if errors.As(err, &typed) {
				return blocked("run: "+typed.Message, typed.Hint)
			}
			return blocked("run: "+err.Error(), "pass a path that exists in the repo.")
		}
		targeted = !plan.RecordReceipt
		if options.Target == nil && len(cfg.FastCommand) == 0 && engineName == "go" {
			modules := testplan.GoModuleDirs(root)
			if len(modules) > 1 {
				invocations = make([]invocation, 0, len(modules))
				for _, module := range modules {
					label := ""
					if rel, relErr := filepath.Rel(root, module); relErr == nil && rel != "." {
						label = filepath.ToSlash(rel)
					}
					invocations = append(invocations, invocation{
						Argv:  testplan.WithGoDir(plan.Argv, module, root),
						Label: label,
					})
				}
			}
		}
	}
	if len(invocations) == 0 {
		invocations = []invocation{{Argv: plan.Argv}}
	}

	initialTree, ok := git.WorktreeTreeHash(root)
	if !ok {
		return blocked(
			"run: cannot compute the worktree tree hash.",
			"check that `git add -A` / `git write-tree` work in this repo.",
		)
	}

	timeout := options.Timeout
	if timeout <= 0 && cfg.RunTimeoutS > 0 {
		timeout = time.Duration(cfg.RunTimeoutS) * time.Second
	}
	var deadline time.Time
	if timeout > 0 {
		deadline = time.Now().Add(timeout)
	}
	ctx := options.Context
	if ctx == nil {
		ctx = context.Background()
	}
	if result, handled, fallback := runScoped(ctx, options, root, cfg, initialTree, timeout, deadline); handled {
		return result
	} else if fallback != "" {
		defer func() { out.Notice = fallback }()
	}
	invocationName := "dfs-cli run"
	if plan.Label != "all" {
		invocationName += " " + plan.Label
	}

	if !acceptance && options.Target == nil && plan.Label == "all" && engineName == "go" && cfg.ReuseFull {
		if result, handled := runWithLocalReuse(ctx, root, cfg, plan, initialTree, timeout, deadline, invocations, options); handled {
			return result
		}
	}
	if reuse.ResumeEligible(cfg.Resume, acceptance, options.Target, engineName, plan.Label, len(cfg.FastCommand) > 0) {
		return runWithResume(ctx, root, plan, initialTree, timeout, deadline, engineName, effectiveCommand, changes, options)
	}
	results, failure := executeInvocations(ctx, root, invocations, timeout, deadline, options)
	if failure != nil {
		return *failure
	}

	combined, exitCode, failedModules := aggregateResults(results, invocations)
	emptyReason := engine.EmptyRunReason(engineName, combined)
	if emptyReason != "" {
		action := "point the target at real tests; an empty run is not a pass."
		if acceptance {
			action = "configure a command that runs real checks; an empty run is not a pass."
		}
		return blockedWithTail(
			combined,
			fmt.Sprintf("run: zero test cases executed — %s.", emptyReason),
			action,
		)
	}
	if exitCode != 0 {
		reason := fmt.Sprintf("run: `%s` exited %d.", strings.Join(plan.Argv, " "), exitCode)
		if len(failedModules) > 0 {
			reason = fmt.Sprintf("run: go test failed in module(s): %s (exit %d).", strings.Join(failedModules, ", "), exitCode)
		}
		return blockedWithTail(
			combined,
			reason,
			fmt.Sprintf("fix the failure above, then re-run `%s`.", invocationName),
		)
	}

	finalTree, ok := git.WorktreeTreeHash(root)
	if !ok {
		return blockedWithTail(
			combined,
			"run: cannot compute the worktree tree hash.",
			"check that `git add -A` / `git write-tree` work in this repo.",
		)
	}

	verdict := receipt.Decide(0, "", targeted, initialTree, finalTree)
	switch verdict.Kind {
	case receipt.VerdictTreeChanged:
		return blockedWithTail(
			combined,
			"run: worktree changed while tests were running; no new receipt was issued.",
			fmt.Sprintf("stop concurrent edits or tracked output writes, then re-run `%s`.", invocationName),
		)
	case receipt.VerdictTargetedPass:
		return Result{
			ExitCode: 0, Kind: KindTargeted, Tail: combined, Scope: plan.Label, TreeHash: initialTree,
		}
	case receipt.VerdictRecordPass:
		accepted := ""
		target := plan.Label
		if acceptance {
			target = "acceptance"
			accepted = receipt.AcceptanceKey(initialTree, plan.Argv)
		}
		if _, failure := recordPass(root, initialTree, target, accepted, combined, nowUTC()); failure != nil {
			return *failure
		}
		kind := KindVerified
		scope := plan.Label
		if acceptance {
			kind = KindVerifiedRepository
			scope = "acceptance"
		}
		return Result{
			ExitCode: 0, Kind: kind, Tail: combined, Scope: scope, TreeHash: initialTree,
		}
	default:
		return blockedWithTail(combined, "run: unexpected receipt verdict.", "re-run `dfs-cli run`.")
	}
}

func executeInvocations(ctx context.Context, root string, invocations []invocation, timeout time.Duration, deadline time.Time, options Options) ([]process.Result, *Result) {
	results := make([]process.Result, 0, len(invocations))
	for _, inv := range invocations {
		requestTimeout := time.Duration(0)
		if timeout > 0 {
			remaining := time.Until(deadline)
			if remaining <= 0 {
				result := timeoutBlocked(combineResults(results, invocations), timeout, nil)
				return nil, &result
			}
			requestTimeout = remaining
		}
		env := engine.SpawnEnv(root, inv.Argv, os.Environ())
		request := withHeartbeat(process.Request{
			Argv: inv.Argv, Dir: root, Env: env, Timeout: requestTimeout,
		}, options, inv.Argv)
		proc, startErr := process.Run(ctx, request)
		if startErr != nil {
			var typed *process.StartError
			if errors.As(startErr, &typed) && typed.NotFound {
				result := blocked(
					fmt.Sprintf("run: test engine '%s' is not on PATH", typed.Argv0),
					"install it, or fix the configured command in .dfs.toml.",
				)
				return nil, &result
			}
			result := blocked(
				"run: could not start the test engine — "+startErr.Error(),
				"fix the configured command in .dfs.toml and re-run.",
			)
			return nil, &result
		}
		if proc.Outcome == process.OutcomeTimedOut {
			result := timeoutBlocked(combineResults(append(results, proc), invocations), timeout, proc.CleanupError)
			return nil, &result
		}
		if proc.Outcome == process.OutcomeCanceled {
			reason := "run: canceled; no new receipt was issued."
			if proc.CleanupError != nil {
				reason += " Process-tree cleanup incomplete: " + proc.CleanupError.Error() + "."
			}
			result := blockedWithTail(combineResults(append(results, proc), invocations), reason, "re-run `dfs-cli run` when ready.")
			return nil, &result
		}
		if proc.CleanupError != nil {
			result := blockedWithTail(
				combineResults(append(results, proc), invocations),
				"run: process-tree cleanup incomplete — "+proc.CleanupError.Error()+".",
				"check for leftover test processes, then re-run `dfs-cli run`.",
			)
			return nil, &result
		}
		results = append(results, proc)
	}
	return results, nil
}

func recordPass(root, tree, target, accepted, tail, verifiedAt string) (storage.Record, *Result) {
	gitDir, ok := git.Dir(root)
	if !ok {
		result := blockedWithTail(tail, "run: cannot resolve the git directory.", "run this from inside a Git repository.")
		return storage.Record{}, &result
	}
	statePath := storage.StatePath(gitDir)
	previous := storage.Load(statePath)
	proof := receipt.NewPass(tree, target, verifiedAt, accepted, previous.AcceptanceKey)
	record := storage.Record{
		TreeHash: proof.TreeHash, Target: proof.Target, VerifiedAt: proof.VerifiedAt,
		FailCount: proof.FailCount, AcceptanceKey: proof.AcceptanceKey,
	}
	if saveErr := storage.Save(statePath, record); saveErr != nil {
		result := blockedWithTail(
			tail,
			"run: could not save the receipt — "+saveErr.Error(),
			"check permissions on the Git directory, then re-run `dfs-cli run`.",
		)
		return storage.Record{}, &result
	}
	return record, nil
}

func timeoutBlocked(combined string, timeout time.Duration, cleanupErr error) Result {
	reason := "run: soft timeout."
	if timeout > 0 {
		reason = fmt.Sprintf("run: soft timeout after %s.", formatTimeout(timeout))
	}
	if cleanupErr != nil {
		reason += " Process-tree cleanup incomplete: " + cleanupErr.Error() + "."
	}
	return blockedWithTail(
		combined,
		reason,
		"raise `[tests].run_timeout_s`, use a narrower target or `fast_command`, then re-run `dfs-cli run`.",
	)
}

func combineResults(results []process.Result, invocations []invocation) string {
	if len(results) == 0 {
		return ""
	}
	if len(invocations) == 1 && len(results) == 1 {
		return results[0].Stdout + results[0].Stderr
	}
	var stdout strings.Builder
	var stderr strings.Builder
	for index, proc := range results {
		label := "."
		if index < len(invocations) && invocations[index].Label != "" {
			label = invocations[index].Label
		}
		header := fmt.Sprintf("== go module %s ==\n", label)
		stdout.WriteString(header)
		stdout.WriteString(proc.Stdout)
		if proc.Stderr != "" {
			stderr.WriteString(header)
			stderr.WriteString(proc.Stderr)
		}
	}
	return stdout.String() + stderr.String()
}

func aggregateResults(results []process.Result, invocations []invocation) (string, int, []string) {
	if len(results) == 1 && len(invocations) == 1 {
		return results[0].Stdout + results[0].Stderr, results[0].ExitCode, nil
	}
	passing := make([]int, 0, len(results))
	failing := make([]int, 0)
	failedModules := make([]string, 0)
	exitCode := 0
	for index, proc := range results {
		if proc.ExitCode != 0 {
			failing = append(failing, index)
			label := "."
			if index < len(invocations) && invocations[index].Label != "" {
				label = invocations[index].Label
			}
			failedModules = append(failedModules, label)
			if exitCode == 0 {
				exitCode = proc.ExitCode
			}
		} else {
			passing = append(passing, index)
		}
	}
	order := append(passing, failing...)
	var stdout strings.Builder
	var stderr strings.Builder
	for _, index := range order {
		proc := results[index]
		label := "."
		if index < len(invocations) && invocations[index].Label != "" {
			label = invocations[index].Label
		}
		header := fmt.Sprintf("== go module %s ==\n", label)
		stdout.WriteString(header)
		stdout.WriteString(proc.Stdout)
		if proc.Stderr != "" {
			stderr.WriteString(header)
			stderr.WriteString(proc.Stderr)
		}
	}
	return stdout.String() + stderr.String(), exitCode, failedModules
}
